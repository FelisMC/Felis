package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"felis.lolicon.best/internal/randid"
)

const (
	apiTokenPrefix      = "felis_pat_"
	APITokensEnabledKey = "api_tokens_enabled"
	maxAPITokensPerUser = 10
	maxAPITokenName     = 64
	apiTokenMaxLife     = 365 * 24 * time.Hour
	adminTokenMaxLife   = 90 * 24 * time.Hour
	apiTokenTouchEvery  = time.Minute
	// apiTokenShown is how many characters after the prefix identify a key in lists and audits.
	apiTokenShown = 8
)

var ErrAPITokenLimit = errors.New("api token limit reached")

// APIToken never carries the key itself; Prefix is the start of the key shown to its owner.
type APIToken struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Prefix string   `json:"prefix"`
	Scope  KeyScope `json:"scope"`
	Admin  bool     `json:"admin"`
	// App is the address that an application signed in from; a key made by hand has none.
	App        string     `json:"app,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	UserID     string     `json:"-"`
}

func newAPIToken() (key, prefix, hash string) {
	key = apiTokenPrefix + newSessionToken()
	return key, key[:len(apiTokenPrefix)+apiTokenShown], hashAPIToken(key)
}

func hashAPIToken(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// bearerAPIToken takes the tokens of applications at /mcp alone, the only resource they are issued for.
func bearerAPIToken(r *http.Request) (string, bool) {
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	return key, strings.HasPrefix(key, apiTokenPrefix) || r.URL.Path == mcpPath && strings.HasPrefix(key, oauthAccessPrefix)
}

// keyOnlyRequest is a request authenticated by an API key alone, which a browser cannot forge across sites.
func keyOnlyRequest(r *http.Request) bool {
	_, ok := bearerAPIToken(r)
	return ok && r.Header.Get("Cookie") == ""
}

func apiTokensEnabled(ctx context.Context, repo Repo) (bool, error) {
	raw, err := repo.GetSetting(ctx, APITokensEnabledKey)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return false, nil
	}
	return enabled, nil
}

// keysAccepted needs both sign-in and API keys to be on.
func keysAccepted(ctx context.Context, repo Repo) (bool, error) {
	signIn, err := localAuthEnabledStatus(ctx, repo)
	if err != nil || !signIn {
		return false, err
	}
	return apiTokensEnabled(ctx, repo)
}

func (s SessionAuth) authenticateAPIToken(r *http.Request, key string) (*Principal, error) {
	if _, err := r.Cookie(sessionCookieName); err == nil {
		return nil, fmt.Errorf("a request carries either a session or an API key")
	}
	ctx := r.Context()
	accepted, err := keysAccepted(ctx, s.Repo)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %w", errAuthBackend, err)
	case !accepted:
		return nil, fmt.Errorf("api keys are disabled")
	}
	now := s.now()
	u, tok, err := s.Repo.APITokenUser(ctx, hashAPIToken(key), now)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, fmt.Errorf("invalid api key: %w", err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", errAuthBackend, err)
	}
	if tok.LastUsedAt == nil || now.Sub(*tok.LastUsedAt) >= apiTokenTouchEvery {
		if err := s.Repo.TouchAPIToken(ctx, tok.ID, now); err != nil {
			log.Printf("api: record api key use (request_id=%s): %v", requestIDFromContext(ctx), err)
		}
	}
	return &Principal{
		UserID:         u.ID,
		Username:       u.Username,
		Email:          u.Email,
		Role:           u.Role,
		ViaAdminAccess: tok.Admin && s.viaAdminAccess(r, u.Role),
		EmailVerified:  u.EmailVerified,
		APIKey:         tok.Prefix,
		KeyID:          tok.ID,
		KeyScope:       tok.Scope,
	}, nil
}

// requireSessionCaller keeps key management in a browser session so a leaked key cannot mint or hide keys.
func requireSessionCaller(w http.ResponseWriter, r *http.Request, p *Principal) bool {
	if p == nil || !p.ViaSession {
		writeError(w, r, newError(http.StatusForbidden, "session_required",
			"API keys are managed from a signed-in session"))
		return false
	}
	return true
}

func (a *API) handleListAPITokens(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireSessionCaller(w, r, p) {
		return
	}
	enabled, err := apiTokensEnabled(r.Context(), a.Repo)
	if err != nil {
		writeError(w, r, err)
		return
	}
	tokens, err := a.Repo.ListAPITokens(r.Context(), p.UserID, a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if tokens == nil {
		tokens = []APIToken{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": enabled, "limit": maxAPITokensPerUser, "can_create_admin": p.IsAdmin(), "tokens": tokens,
	})
}

type keyRequest struct {
	Name      string     `json:"name"`
	Scope     KeyScope   `json:"scope"`
	Admin     bool       `json:"admin"`
	ExpiresAt *time.Time `json:"expires_at"`
}

// newKeyRecord checks what the signed-in person p asked for; the caller still gives the key its Prefix.
func newKeyRecord(p *Principal, req keyRequest, now time.Time) (*APIToken, error) {
	refuse := func(format string, a ...any) error {
		return newError(http.StatusBadRequest, "bad_api_token", format, a...)
	}
	name := strings.TrimSpace(req.Name)
	maxLife := apiTokenMaxLife
	if req.Admin {
		maxLife = adminTokenMaxLife
	}
	switch {
	case name == "" || utf8.RuneCountInString(name) > maxAPITokenName:
		return nil, refuse("name must be 1 to %d characters", maxAPITokenName)
	case strings.IndexFunc(name, func(c rune) bool { return c < 0x20 || c == 0x7f }) >= 0:
		return nil, refuse("name must be a single line")
	case !req.Scope.valid():
		return nil, refuse("scope must be read, operate or full")
	case req.ExpiresAt == nil:
		return nil, refuse("a key needs an expiry date")
	case !req.ExpiresAt.After(now):
		return nil, refuse("expires_at must be in the future")
	case req.ExpiresAt.Sub(now) > maxLife:
		return nil, refuse("a key lasts at most %d days", int(maxLife/(24*time.Hour)))
	case req.Admin && !p.IsAdmin():
		return nil, newError(http.StatusForbidden, "forbidden", "only staff on the operator console create admin keys")
	}
	return &APIToken{
		ID: randid.Hex(12), UserID: p.UserID, Name: name, Scope: req.Scope, Admin: req.Admin, ExpiresAt: new(req.ExpiresAt.UTC()),
	}, nil
}

func writeKeyLimitError(w http.ResponseWriter, r *http.Request, err error, limit int, what string) {
	switch {
	case errors.Is(err, ErrAPITokenLimit):
		writeError(w, r, newError(http.StatusConflict, "api_token_limit", "an account has at most %d %s", limit, what))
	case errors.Is(err, ErrNotFound):
		writeError(w, r, errUnauthorized)
	default:
		writeError(w, r, err)
	}
}

func keyAudit(t *APIToken) map[string]any {
	detail := map[string]any{"id": t.ID, "prefix": t.Prefix, "scope": t.Scope, "admin": t.Admin}
	if t.App != "" {
		detail["app"] = t.App
	}
	return detail
}

func (a *API) handleCreateAPIToken(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireSessionCaller(w, r, p) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body keyRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if !a.requireAPITokens(w, r) {
		return
	}
	now := a.now()
	tok, err := newKeyRecord(p, body, now)
	if err != nil {
		writeError(w, r, err)
		return
	}
	key, prefix, hash := newAPIToken()
	tok.Prefix = prefix
	if err := a.Repo.CreateAPIToken(r.Context(), tok, hash, callerSessionHash(r, p), maxAPITokensPerUser, now); err != nil {
		writeKeyLimitError(w, r, err, maxAPITokensPerUser, "API keys")
		return
	}
	a.auditDetail(r, "account.api_token.create", "", keyAudit(tok))
	a.notifyKeyAdded(r, p, tok)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, struct {
		*APIToken
		Token string `json:"token"`
	}{tok, key})
}

func (a *API) handleRevokeAPIToken(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireSessionCaller(w, r, p) {
		return
	}
	id := r.PathValue("id")
	if err := a.Repo.RevokeAPIToken(r.Context(), p.UserID, id, a.now()); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.auditDetail(r, "account.api_token.revoke", "", map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}

type apiTokenSettingsView struct {
	Enabled  bool   `json:"enabled"`
	Revision string `json:"revision"`
}

func (a *API) readAPITokenSettings(ctx context.Context) (apiTokenSettingsView, []byte, error) {
	raw, err := a.Repo.GetSetting(ctx, APITokensEnabledKey)
	switch {
	case errors.Is(err, ErrNotFound):
		raw = nil
	case err != nil:
		return apiTokenSettingsView{}, nil, err
	}
	enabled, err := apiTokensEnabled(ctx, a.Repo)
	if err != nil {
		return apiTokenSettingsView{}, nil, err
	}
	return apiTokenSettingsView{Enabled: enabled, Revision: revisionOf(enabled)}, raw, nil
}

func (a *API) handleGetAPITokenSettings(w http.ResponseWriter, r *http.Request) {
	view, _, err := a.readAPITokenSettings(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) handleSetAPITokenSettings(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body struct {
		Enabled  *bool  `json:"enabled"`
		Revision string `json:"revision"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.Enabled == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "enabled is required"))
		return
	}
	current, expected, err := a.readAPITokenSettings(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Revision != current.Revision {
		writeError(w, r, newError(http.StatusConflict, "conflict", "the API key setting changed; reload before saving"))
		return
	}
	raw, _ := json.Marshal(*body.Enabled)
	if err := a.Repo.CompareAndSetSetting(r.Context(), APITokensEnabledKey, expected, raw); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.auditDetail(r, "platform.api_tokens", "platform", map[string]any{"enabled": *body.Enabled})
	view, _, err := a.readAPITokenSettings(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
