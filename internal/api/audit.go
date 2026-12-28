package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"felis.lolicon.best/internal/metrics"
)

// Completed actions never fail for their audit entry: it is kept while the database is away, and logged and counted once lost.

const (
	// auditWriteTimeout bounds inserts that outlive the request, preventing disconnects from cancelling audit records.
	auditWriteTimeout = 5 * time.Second
	auditKeptMax      = 5000
	auditUserAgentMax = 256
	anonymousActor    = "anonymous"
)

// auditActor excludes unverified session email addresses to prevent impersonation in audit display names.
func auditActor(p *Principal) string {
	switch {
	case p == nil:
		return anonymousActor
	case p.Email != "" && (p.EmailVerified || (!p.ViaSession && p.APIKey == "")):
		return p.Email
	case p.Username != "":
		return p.Username
	case p.UserID != "":
		return p.UserID
	}
	return anonymousActor
}

// audit stores target in server_name, including non-server object IDs.
func (a *API) audit(r *http.Request, action, target string) {
	a.auditDetail(r, action, target, nil)
}

func (a *API) auditDetail(r *http.Request, action, target string, payload map[string]any) {
	p := principalFromContext(r.Context())
	e := AuditEntry{Actor: auditActor(p), Action: action, ServerName: target}
	if p != nil {
		e.ActorUserID = p.UserID
	}
	if payload != nil {
		e.Payload = auditPayload(payload)
	}
	a.auditEntry(r, e)
}

// auditUser adds the username to the payload, because server_name holds only the account ID.
func (a *API) auditUser(r *http.Request, action, id string, payload map[string]any) {
	if u, err := a.Repo.UserDetail(r.Context(), id); err == nil {
		named := map[string]any{"username": u.Username}
		maps.Copy(named, payload)
		payload = named
	}
	a.auditDetail(r, action, id, payload)
}

// accountAuditEntry builds an audit record from request metadata for deferred async writes.
func (a *API) accountAuditEntry(r *http.Request, u *StaffUser, action, target string) AuditEntry {
	return a.auditRecord(r, accountAudit(u, action, target))
}

// auditAccount uses the username because pre-session flows have not yet verified the address.
func (a *API) auditAccount(r *http.Request, u *StaffUser, action, target string) {
	a.auditEntry(r, accountAudit(u, action, target))
}

func accountAudit(u *StaffUser, action, target string) AuditEntry {
	e := AuditEntry{Actor: anonymousActor, Action: action, ServerName: target}
	if u != nil {
		e.Actor, e.ActorUserID = u.Username, u.ID
	}
	return e
}

func (a *API) auditEntry(r *http.Request, e AuditEntry) {
	a.writeAudit(r.Context(), a.auditRecord(r, e))
}

// auditRecord defaults Source to external; internal callers must set it and their component actor.
func (a *API) auditRecord(r *http.Request, e AuditEntry) AuditEntry {
	external := e.Source == ""
	if external {
		e.Source = "external"
		if p := principalFromContext(r.Context()); p != nil && p.APIKey != "" {
			e.Source = "api_key:" + p.APIKey
		}
	}
	e.RequestID = requestIDFromContext(r.Context())
	if external {
		if ip := a.clientIP(r); ip.IsValid() {
			e.ClientIP = ip.String()
		}
		e.UserAgent = truncateUTF8(r.UserAgent(), auditUserAgentMax)
	}
	return e
}

func (a *API) writeAudit(ctx context.Context, e AuditEntry) {
	at := a.now()
	err := insertAudit(ctx, a.Repo.Audit, e)
	switch {
	case err == nil:
	case platformUnavailable(err) && a.keepAudit(e, at):
		log.Printf("audit: kept %s until the database answers (user %q, request_id=%s): %v",
			e.Action, e.ActorUserID, e.RequestID, err)
	default:
		auditLost(e, err)
	}
}

func insertAudit(ctx context.Context, insert func(context.Context, AuditEntry) error, e AuditEntry) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditWriteTimeout)
	defer cancel()
	return insert(ctx, e)
}

func auditLost(e AuditEntry, err error) {
	metrics.AuditWriteFailuresTotal.Inc()
	log.Printf("audit: lost %s (user %q, request_id=%s): %v", e.Action, e.ActorUserID, e.RequestID, err)
}

// keepAudit stores an entry for FlushAudit; false means there is no room for it.
func (a *API) keepAudit(e AuditEntry, at time.Time) bool {
	a.auditMu.Lock()
	defer a.auditMu.Unlock()
	if len(a.auditKept) >= auditKeptMax {
		return false
	}
	e.At = at
	a.auditKept = append(a.auditKept, e)
	return true
}

func (a *API) oldestKeptAudit() (AuditEntry, bool) {
	a.auditMu.Lock()
	defer a.auditMu.Unlock()
	if len(a.auditKept) == 0 {
		return AuditEntry{}, false
	}
	return a.auditKept[0], true
}

func (a *API) dropOldestKeptAudit() {
	a.auditMu.Lock()
	defer a.auditMu.Unlock()
	a.auditKept = a.auditKept[1:]
}

// FlushAudit writes the kept entries, oldest first, until the database stops answering.
func (a *API) FlushAudit() {
	a.auditFlushMu.Lock()
	defer a.auditFlushMu.Unlock()
	a.flushAuditLocked()
}

func (a *API) flushAuditLocked() {
	for {
		e, ok := a.oldestKeptAudit()
		if !ok {
			return
		}
		err := insertAudit(context.Background(), a.Repo.AuditOnce, e)
		if platformUnavailable(err) {
			return
		}
		if err != nil {
			auditLost(e, err)
		}
		a.dropOldestKeptAudit()
	}
}

// CloseAudit flushes a last time and reports every entry the process takes with it.
func (a *API) CloseAudit() {
	a.auditFlushMu.Lock()
	defer a.auditFlushMu.Unlock()
	a.flushAuditLocked()
	a.auditMu.Lock()
	defer a.auditMu.Unlock()
	for _, e := range a.auditKept {
		auditLost(e, errors.New("the process stopped before the database answered"))
	}
	a.auditKept = nil
}

// authFailure records detailed reasons for operators while login responses remain uniform.
func (a *API) authFailure(r *http.Request, door, reason string, u *StaffUser) {
	metrics.AuthFailuresTotal.WithLabelValues(door, reason).Inc()
	e := AuditEntry{Action: "auth." + door + ".failed", Payload: auditPayload(map[string]any{"reason": reason})}
	switch p := principalFromContext(r.Context()); {
	case u != nil:
		e.Actor, e.ActorUserID = cmp.Or(u.Username, u.ID), u.ID
	case p != nil:
		e.Actor, e.ActorUserID = auditActor(p), p.UserID
	default:
		e.Actor = anonymousActor
	}
	a.auditEntry(r, e)
}

// passkeyAssertionRejected records only policy refusals; false leaves unrelated faults for the caller to handle.
func (a *API) passkeyAssertionRejected(r *http.Request, door string, u *StaffUser, credentialID string, err error) bool {
	var reason string
	switch {
	case errors.Is(err, errPasskeyClonedAuthenticator):
		reason = "clone_rejected"
	case errors.Is(err, errPasskeyUserNotVerified):
		reason = "uv_rejected"
	default:
		return false
	}
	metrics.AuthFailuresTotal.WithLabelValues(door, reason).Inc()
	action := "auth.passkey_" + reason
	if u == nil {
		a.audit(r, action, credentialID)
	} else {
		a.auditAccount(r, u, action, credentialID)
	}
	return true
}

func isOTPRefusal(err error) bool {
	return errors.Is(err, ErrOTPInvalid) || errors.Is(err, ErrOTPLocked) || errors.Is(err, ErrOTPAccountLocked)
}

func otpFailureReason(err error) string {
	switch {
	case errors.Is(err, ErrOTPAccountLocked):
		return "account_locked"
	case errors.Is(err, ErrOTPLocked):
		return "code_locked"
	}
	return "bad_code"
}

func auditPayload(v map[string]any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func truncateUTF8(s string, n int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
