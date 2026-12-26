package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/mailsettings"
)

// MailSettings prefers the panel relay over host config and refreshes it without restarting the API.
type MailSettings struct {
	Repo Repo
	// Host is nil when no relay is configured in felis.toml.
	Host *mailsettings.Settings
	// NewMailer must return a sender supporting Ping and SendNotice.
	NewMailer func(mailsettings.Settings) OTPMailer

	mu     sync.Mutex
	cached *resolvedMail
	at     time.Time
}

type resolvedMail struct {
	raw   []byte
	panel *mailsettings.Settings
}

const mailSettingsTTL = 15 * time.Second

func (m *MailSettings) resolve(ctx context.Context, now time.Time) (resolvedMail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cached != nil && now.Sub(m.at) < mailSettingsTTL {
		return *m.cached, nil
	}
	raw, err := m.Repo.GetSetting(ctx, mailsettings.Key)
	if errors.Is(err, ErrNotFound) {
		raw, err = nil, nil
	}
	if err != nil {
		if m.cached != nil {
			// Retain the last known relay during store outages.
			return *m.cached, nil
		}
		return resolvedMail{}, err
	}
	panel, err := mailsettings.Parse(raw)
	if err != nil {
		return resolvedMail{}, err
	}
	m.cached, m.at = &resolvedMail{raw: raw, panel: panel}, now
	return *m.cached, nil
}

func (m *MailSettings) invalidate() {
	m.mu.Lock()
	m.cached = nil
	m.mu.Unlock()
}

func (m *MailSettings) effective(r resolvedMail) (*mailsettings.Settings, string) {
	switch {
	case r.panel != nil:
		return r.panel, "panel"
	case m.Host != nil:
		return m.Host, "host"
	}
	return nil, "none"
}

func mailPerHour(perHour int) int {
	if perHour <= 0 {
		return config.DefaultMailPerHour
	}
	return perHour
}

// hourlyLimit counts the burst towards the hour, so that no hour passes the cap.
func hourlyLimit(perHour int) RateLimit {
	burst := max(perHour/4, min(perHour/2, 5), 1)
	return RateLimit{Burst: burst, PerMinute: float64(max(perHour-burst, 1)) / 60}
}

// MailRateLimit is the hourly cap for all mail of the install.
func MailRateLimit(perHour int) RateLimit {
	return hourlyLimit(mailPerHour(perHour))
}

// UnauthMailRateLimit allows anonymous login requests 40% of the hourly cap so they cannot starve other mail.
func UnauthMailRateLimit(perHour int) RateLimit {
	return hourlyLimit(max(mailPerHour(perHour)*2/5, 1))
}

type mailKind uint8

const (
	mailAccountNotice mailKind = iota
	mailSignedInCode
	mailAnonymousCode
	mailServerNotice
)

// mailReserve is the share of the install-wide burst that a kind leaves to more important mail.
func mailReserve(kind mailKind) float64 {
	switch kind {
	case mailAccountNotice:
		return 0
	case mailSignedInCode, mailAnonymousCode:
		return 0.125
	}
	return 0.5
}

func (a *API) peekMail(kind mailKind) (bool, time.Duration) {
	if kind == mailAnonymousCode {
		if ok, wait := a.unauthMailGate().peek(unauthMailGateKey); !ok {
			return false, wait
		}
	}
	return a.mailGate().peekAbove(mailGateKey, mailReserve(kind))
}

func (a *API) takeMail(kind mailKind) (bool, time.Duration) {
	if kind != mailAnonymousCode {
		return a.mailGate().takeAbove(mailGateKey, mailReserve(kind))
	}
	if ok, wait := a.unauthMailGate().take(unauthMailGateKey); !ok {
		return false, wait
	}
	ok, wait := a.mailGate().takeAbove(mailGateKey, mailReserve(kind))
	if !ok {
		a.unauthMailGate().refund(unauthMailGateKey)
	}
	return ok, wait
}

func (a *API) mailer(ctx context.Context) OTPMailer {
	if a.MailSettings == nil {
		return a.Mailer
	}
	r, err := a.MailSettings.resolve(ctx, a.now())
	if err != nil {
		log.Printf("api: mail settings unreadable, using felis.toml's relay: %v", err)
		return a.Mailer
	}
	relay, _ := a.MailSettings.effective(r)
	if relay == nil {
		return nil
	}
	a.mailGate().setLimit(MailRateLimit(relay.MaxPerHour))
	a.unauthMailGate().setLimit(UnauthMailRateLimit(relay.MaxPerHour))
	a.unauthSourceMailGate().setLimit(unauthSourceMailLimit(UnauthMailRateLimit(relay.MaxPerHour)))
	return a.MailSettings.NewMailer(*relay)
}

// mailSettingsView exposes only password_set, never the stored password.
type mailSettingsView struct {
	Source      string `json:"source"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	From        string `json:"from"`
	Username    string `json:"username"`
	PasswordSet bool   `json:"password_set"`
	RequireTLS  bool   `json:"require_tls"`
	MaxPerHour  int    `json:"max_per_hour"`
	Revision    string `json:"revision"`
}

// mailSettingsRequest keeps the effective password when Password is nil.
type mailSettingsRequest struct {
	Host       string  `json:"host"`
	Port       int     `json:"port"`
	From       string  `json:"from"`
	Username   string  `json:"username"`
	Password   *string `json:"password"`
	RequireTLS bool    `json:"require_tls"`
	MaxPerHour int     `json:"max_per_hour"`
	Revision   string  `json:"revision"`
}

// mailRevision leaves the password out so that the revision cannot be used to check guesses at it.
func mailRevision(panel *mailsettings.Settings) string {
	if panel == nil {
		return ""
	}
	visible := *panel
	visible.Password = ""
	return revisionOf(visible)
}

func (a *API) mailSettingsReady(w http.ResponseWriter, r *http.Request) bool {
	if a.MailSettings == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "mail_settings_unavailable", "mail settings are not available on this install"))
		return false
	}
	return true
}

func (a *API) mailSettingsView(res resolvedMail) mailSettingsView {
	relay, source := a.MailSettings.effective(res)
	view := mailSettingsView{Source: source, Revision: mailRevision(res.panel)}
	if relay != nil {
		view.Host, view.Port, view.From, view.Username = relay.Host, relay.Port, relay.From, relay.Username
		view.PasswordSet, view.RequireTLS, view.MaxPerHour = relay.Password != "", relay.RequireTLS, relay.MaxPerHour
	}
	return view
}

func (a *API) handleGetMailSettings(w http.ResponseWriter, r *http.Request) {
	if !a.mailSettingsReady(w, r) {
		return
	}
	a.MailSettings.invalidate()
	res, err := a.MailSettings.resolve(r.Context(), a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a.mailSettingsView(res))
}

func (a *API) submittedRelay(w http.ResponseWriter, r *http.Request) (mailsettings.Settings, resolvedMail, mailSettingsRequest, bool) {
	var body mailSettingsRequest
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return mailsettings.Settings{}, resolvedMail{}, body, false
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return mailsettings.Settings{}, resolvedMail{}, body, false
	}
	a.MailSettings.invalidate()
	res, err := a.MailSettings.resolve(r.Context(), a.now())
	if err != nil {
		writeError(w, r, err)
		return mailsettings.Settings{}, resolvedMail{}, body, false
	}
	s := mailsettings.Settings{
		Host: strings.TrimSpace(body.Host), Port: body.Port, From: strings.TrimSpace(body.From),
		Username: body.Username, RequireTLS: body.RequireTLS, MaxPerHour: body.MaxPerHour,
	}
	if body.Password != nil {
		s.Password = *body.Password
	} else if current, _ := a.MailSettings.effective(res); current != nil &&
		current.Host == s.Host && current.Port == s.Port && current.Username == s.Username {
		// The stored password goes only to the relay and account it was entered for.
		s.Password = current.Password
	}
	if err := s.Validate(); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "%s", err))
		return mailsettings.Settings{}, resolvedMail{}, body, false
	}
	return s, res, body, true
}

type relayPinger interface {
	Ping(ctx context.Context) error
}

// handleSetMailSettings verifies the sender before saving to avoid breaking authentication and account recovery mail.
func (a *API) handleSetMailSettings(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) || !a.mailSettingsReady(w, r) {
		return
	}
	s, res, body, ok := a.submittedRelay(w, r)
	if !ok {
		return
	}
	if body.Revision != mailRevision(res.panel) {
		writeError(w, r, newError(http.StatusConflict, "mail_settings_changed", "the mail settings changed; reload before saving"))
		return
	}
	pinger, ok := a.MailSettings.NewMailer(s).(relayPinger)
	if !ok {
		writeError(w, r, newError(http.StatusServiceUnavailable, "mail_settings_unavailable", "this install cannot check a relay"))
		return
	}
	if err := pinger.Ping(r.Context()); err != nil {
		writeError(w, r, relayTestError(err))
		return
	}
	value, _ := json.Marshal(s)
	err := a.MailSettings.Repo.CompareAndSetSetting(r.Context(), mailsettings.Key, res.raw, value)
	if errors.Is(err, ErrConflict) {
		writeError(w, r, newError(http.StatusConflict, "mail_settings_changed", "the mail settings changed; reload before saving"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	a.MailSettings.invalidate()
	a.audit(r, "smtp.updated", s.Host)
	writeJSON(w, http.StatusOK, a.mailSettingsView(resolvedMail{raw: value, panel: &s}))
}

// handleClearMailSettings stores JSON null rather than deleting the row so concurrent saves still use compare-and-set.
func (a *API) handleClearMailSettings(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) || !a.mailSettingsReady(w, r) {
		return
	}
	a.MailSettings.invalidate()
	res, err := a.MailSettings.resolve(r.Context(), a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if res.panel == nil {
		writeJSON(w, http.StatusOK, a.mailSettingsView(res))
		return
	}
	if err := a.MailSettings.Repo.CompareAndSetSetting(r.Context(), mailsettings.Key, res.raw, []byte("null")); err != nil {
		if errors.Is(err, ErrConflict) {
			err = newError(http.StatusConflict, "mail_settings_changed", "the mail settings changed; reload before saving")
		}
		writeError(w, r, err)
		return
	}
	a.MailSettings.invalidate()
	a.audit(r, "smtp.cleared", "")
	writeJSON(w, http.StatusOK, a.mailSettingsView(resolvedMail{raw: []byte("null")}))
}

func (a *API) handleTestMailSettings(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) || !a.mailSettingsReady(w, r) {
		return
	}
	s, _, _, ok := a.submittedRelay(w, r)
	if !ok {
		return
	}
	if ok, wait := a.takeMail(mailSignedInCode); !ok {
		writeError(w, r, errMailRateLimited(wait))
		return
	}
	to := s.From
	if p != nil && p.EmailVerified {
		if u, err := a.Repo.UserByID(r.Context(), p.UserID); err == nil && u.Email != "" {
			to = u.Email
		}
	}
	sender := a.MailSettings.NewMailer(s)
	var err error
	if notice, ok := sender.(noticeSender); ok && to != s.From {
		err = notice.SendNotice(r.Context(), to, "Felis 邮件测试 / mail test",
			"这是一封测试邮件，说明 Felis 可以通过这个邮件服务器发信。\nThis test message shows Felis can send mail through this relay.")
	} else if pinger, ok := sender.(relayPinger); ok {
		err = pinger.Ping(r.Context())
	} else {
		err = errors.New("this install cannot send a test message")
	}
	if err != nil {
		writeError(w, r, relayTestError(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sent_to": to})
}

// relayTestError keeps raw diagnostics in logs because they may expose internal addresses.
func relayTestError(err error) *apiError {
	msg := err.Error()
	log.Printf("api: relay check failed: %v", err)
	code, text := "smtp_failed", "the relay did not accept the test message"
	switch {
	case strings.Contains(msg, "STARTTLS"), strings.Contains(msg, "starttls"), strings.Contains(msg, "tls:"), strings.Contains(msg, "x509"):
		code, text = "smtp_tls", "the relay's TLS could not be established"
	case strings.Contains(msg, "refusing to dial"), strings.Contains(msg, "smtp: dial"), strings.Contains(msg, "smtp: handshake"):
		code, text = "smtp_unreachable", "the relay could not be reached at that host and port"
	case strings.Contains(msg, "unencrypted connection"):
		code, text = "smtp_auth_unencrypted", "the connection to the relay is not encrypted, so the user name and password are not sent"
	case strings.Contains(msg, "smtp: auth"):
		code, text = "smtp_auth", "the relay refused the user name or password"
	case strings.Contains(msg, "MAIL FROM"), strings.Contains(msg, "relay refused mail from"):
		code, text = "smtp_sender_refused", "the relay refused to send from that address"
	case strings.Contains(msg, "RCPT TO"):
		code, text = "smtp_recipient_refused", "the relay refused the recipient"
	}
	return newError(http.StatusBadRequest, code, "%s", text)
}
