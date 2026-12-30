package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Applications sign in to /mcp with OAuth 2.1: public clients, PKCE, and a grant that is an API key with short-lived tokens.

const (
	oauthClientPrefix  = "felis_app_"
	oauthCodePrefix    = "felis_oac_"
	oauthAccessPrefix  = "felis_oat_"
	oauthRefreshPrefix = "felis_ort_"

	oauthKeyLabel       = "felis-oauth-v1"
	oauthCodeLife       = 5 * time.Minute
	oauthAccessLife     = time.Hour
	oauthRetryWindow    = time.Minute
	maxOAuthApps        = 20
	maxOAuthRedirects   = 10
	maxOAuthRedirectLen = 512
	maxOAuthClient      = 2 << 10
	maxOAuthState       = 2 << 10
	maxOAuthForm        = 16 << 10

	oauthAuthorizePath = "/authorize"
	oauthRegisterPath  = "/api/v1/oauth/register"
	oauthTokenPath     = "/api/v1/oauth/token"
)

var ErrOAuthReplayed = errors.New("a spent code or refresh token was presented again")

// OAuthGrant is what an application was signed in with; the hashes are SHA-256.
type OAuthGrant struct {
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	CodeHash      string
	CodeExpiresAt time.Time
}

// OAuthRedemption presents the code of a grant.
type OAuthRedemption struct {
	CodeHash      string
	ClientID      string
	RedirectURI   string
	CodeChallenge string
}

// OAuthTokenHashes are the tokens that a grant changes to.
type OAuthTokenHashes struct {
	Access          string
	AccessExpiresAt time.Time
	Refresh         string
}

// oauthClient is the whole registration; its ID carries it, so nothing is stored for applications that never sign in.
type oauthClient struct {
	Name         string   `json:"n"`
	RedirectURIs []string `json:"r"`
}

func (c oauthClient) id() string {
	raw, _ := json.Marshal(c)
	return oauthClientPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func parseOAuthClient(id string) (oauthClient, bool) {
	var c oauthClient
	encoded, ok := strings.CutPrefix(id, oauthClientPrefix)
	if !ok || len(encoded) > maxOAuthClient {
		return c, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(raw, &c) != nil {
		return c, false
	}
	return c, c.Name == plainClientName(c.Name) && len(c.RedirectURIs) <= maxOAuthRedirects
}

// plainClientName drops characters that could disguise the name an application gives itself.
func plainClientName(name string) string {
	name = strings.TrimSpace(strings.Map(func(c rune) rune {
		if c == utf8.RuneError || !unicode.IsPrint(c) {
			return -1
		}
		return c
	}, name))
	if runes := []rune(name); len(runes) > maxAPITokenName {
		name = strings.TrimSpace(string(runes[:maxAPITokenName]))
	}
	return name
}

var editorSchemes = []string{"cursor", "vscode", "vscode-insiders", "windsurf"}

func parseRedirectURI(raw string) (*url.URL, bool) {
	if len(raw) > maxOAuthRedirectLen || strings.ContainsFunc(raw, func(c rune) bool { return c <= 0x20 || c > 0x7e || c == '#' || c == '\\' }) {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" {
		return nil, false
	}
	return u, u.Scheme == "https" || u.Scheme == "http" && isLoopback(u) || slices.Contains(editorSchemes, u.Scheme)
}

func isLoopback(u *url.URL) bool {
	return slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, strings.ToLower(u.Hostname()))
}

// allows compares exactly, except for the port of an address on the user's own computer, which changes with every sign-in.
func (c oauthClient) allows(raw string) bool {
	u, ok := parseRedirectURI(raw)
	if !ok {
		return false
	}
	return slices.ContainsFunc(c.RedirectURIs, func(registered string) bool {
		known, ok := parseRedirectURI(registered)
		return ok && (registered == raw || u.Scheme == "http" && withoutPort(known) == withoutPort(u))
	})
}

func withoutPort(u *url.URL) string {
	c := *u
	c.Host = strings.ToLower(u.Hostname())
	return c.String()
}

// redirectTarget names where a redirect URI leads, for people to recognise.
func redirectTarget(raw string) string {
	u, ok := parseRedirectURI(raw)
	switch {
	case !ok:
		return ""
	case u.Scheme == "https":
		return u.Host
	case u.Scheme == "http":
		return u.Hostname()
	default:
		return u.Scheme + "://" + u.Host
	}
}

func withQuery(raw string, add url.Values) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	q := u.Query()
	for name, values := range add {
		q[name] = values
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func originOf(r *http.Request) string { return "https://" + r.Host }

// isThisMCP accepts the address of /mcp on this host, or the bare host, which some clients name instead.
func isThisMCP(r *http.Request, resource string) bool {
	u, err := url.Parse(resource)
	return err == nil && u.Scheme == "https" && strings.EqualFold(u.Host, r.Host) && u.RawQuery == "" &&
		slices.Contains([]string{"", "/", mcpPath, mcpPath + "/"}, u.Path)
}

func (a *API) handleProtectedResource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 originOf(r) + mcpPath,
		"resource_name":            "Felis",
		"authorization_servers":    []string{originOf(r)},
		"bearer_methods_supported": []string{"header"},
	})
}

func (a *API) handleAuthorizationServer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	origin := originOf(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         origin,
		"authorization_endpoint":                         origin + oauthAuthorizePath,
		"token_endpoint":                                 origin + oauthTokenPath,
		"registration_endpoint":                          origin + oauthRegisterPath,
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"authorization_response_iss_parameter_supported": true,
	})
}

// writeOAuthError uses the error form of RFC 6749, which applications read instead of the platform's own.
func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

func (a *API) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	refuse := func(code, description string) { writeOAuthError(w, http.StatusBadRequest, code, description) }
	if requireJSONContentType(r) != nil {
		refuse("invalid_client_metadata", "Content-Type must be application/json")
		return
	}
	var body struct {
		Name         string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxOAuthForm)).Decode(&body); err != nil {
		refuse("invalid_client_metadata", "the registration is not valid JSON")
		return
	}
	client := oauthClient{Name: plainClientName(body.Name)}
	for _, uri := range body.RedirectURIs {
		if _, ok := parseRedirectURI(uri); ok {
			client.RedirectURIs = append(client.RedirectURIs, uri)
		}
	}
	if len(client.RedirectURIs) == 0 || len(client.RedirectURIs) > maxOAuthRedirects {
		refuse("invalid_redirect_uri", "redirect_uris needs an https address, an http address on this computer or that of a known editor")
		return
	}
	id := client.id()
	if len(id) > maxOAuthClient {
		refuse("invalid_client_metadata", "the registration is too long")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": id, "client_id_issued_at": a.now().Unix(), "client_name": client.Name, "redirect_uris": client.RedirectURIs,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
}

type oauthRequest struct {
	ResponseType        string `json:"response_type"`
	ClientID            string `json:"client_id"`
	RedirectURI         string `json:"redirect_uri"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	State               string `json:"state"`
	Resource            string `json:"resource"`
}

var sha256Base64 = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func (q oauthRequest) client(r *http.Request) (oauthClient, error) {
	refuse := func(why string) error { return newError(http.StatusBadRequest, "bad_oauth_request", "%s", why) }
	client, ok := parseOAuthClient(q.ClientID)
	switch {
	case !ok:
		return client, refuse("client_id was not issued by this platform")
	case !client.allows(q.RedirectURI):
		return client, refuse("redirect_uri is not one that the application registered")
	case q.ResponseType != "code":
		return client, refuse("response_type must be code")
	case q.CodeChallengeMethod != "S256" || !sha256Base64.MatchString(q.CodeChallenge):
		return client, refuse("the application must send an S256 code_challenge")
	case len(q.State) > maxOAuthState:
		return client, refuse("state is too long")
	case q.Resource != "" && !isThisMCP(r, q.Resource):
		return client, refuse("resource is not the MCP address of this platform")
	}
	return client, nil
}

// answer leads the browser back to the application.
func (q oauthRequest) answer(r *http.Request, name, value string) string {
	add := url.Values{name: {value}, "iss": {originOf(r)}}
	if q.State != "" {
		add.Set("state", q.State)
	}
	return withQuery(q.RedirectURI, add)
}

// requireAPITokens answers for a platform whose Owner has not turned on API keys.
func (a *API) requireAPITokens(w http.ResponseWriter, r *http.Request) bool {
	enabled, err := apiTokensEnabled(r.Context(), a.Repo)
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if !enabled {
		writeError(w, r, newError(http.StatusForbidden, "api_tokens_disabled", "API keys are turned off on this platform"))
	}
	return enabled
}

func (a *API) handleOAuthRequest(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireSessionCaller(w, r, p) || !a.requireAPITokens(w, r) {
		return
	}
	q := r.URL.Query()
	req := oauthRequest{
		ResponseType: q.Get("response_type"), ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"),
		CodeChallenge: q.Get("code_challenge"), CodeChallengeMethod: q.Get("code_challenge_method"),
		State: q.Get("state"), Resource: q.Get("resource"),
	}
	client, err := req.client(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	u, _ := parseRedirectURI(req.RedirectURI)
	writeJSON(w, http.StatusOK, map[string]any{
		"client_name": client.Name, "redirect_target": redirectTarget(req.RedirectURI), "this_computer": u.Scheme != "https",
		"can_create_admin": p.IsAdmin(), "deny_url": req.answer(r, "error", "access_denied"),
	})
}

func (a *API) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireSessionCaller(w, r, p) || !a.requireAPITokens(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body struct {
		Request   oauthRequest `json:"request"`
		Scope     KeyScope     `json:"scope"`
		Admin     bool         `json:"admin"`
		ExpiresAt *time.Time   `json:"expires_at"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	client, err := body.Request.client(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	now, target := a.now(), redirectTarget(body.Request.RedirectURI)
	name := client.Name
	if name == "" {
		name = target
	}
	tok, err := newKeyRecord(p, keyRequest{Name: name, Scope: body.Scope, Admin: body.Admin, ExpiresAt: body.ExpiresAt}, now)
	if err != nil {
		writeError(w, r, err)
		return
	}
	tok.Prefix, tok.App = oauthClientPrefix+tok.ID[:apiTokenShown], target
	code := oauthCodePrefix + newSessionToken()
	err = a.Repo.CreateOAuthGrant(r.Context(), tok, OAuthGrant{
		ClientID: body.Request.ClientID, RedirectURI: body.Request.RedirectURI, CodeChallenge: body.Request.CodeChallenge,
		CodeHash: hashAPIToken(code), CodeExpiresAt: now.Add(oauthCodeLife),
	}, callerSessionHash(r, p), maxOAuthApps, now)
	if err != nil {
		writeKeyLimitError(w, r, err, maxOAuthApps, "authorised applications")
		return
	}
	a.auditDetail(r, "account.app.authorize", "", keyAudit(tok))
	a.notifyKeyAdded(r, p, tok)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"redirect_to": body.Request.answer(r, "code", code)})
}

func (a *API) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	refuse := func(code, description string) { writeOAuthError(w, http.StatusBadRequest, code, description) }
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		refuse("invalid_request", "Content-Type must be application/x-www-form-urlencoded")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthForm)
	if err := r.ParseForm(); err != nil {
		refuse("invalid_request", "the form cannot be read")
		return
	}
	form := r.PostForm
	for _, values := range form {
		if len(values) > 1 {
			refuse("invalid_request", "a parameter is given twice")
			return
		}
	}
	if resource := form.Get("resource"); resource != "" && !isThisMCP(r, resource) {
		refuse("invalid_target", "resource is not the MCP address of this platform")
		return
	}
	key := a.derivedKey(oauthKeyLabel)
	enabled, err := keysAccepted(r.Context(), a.Repo)
	if key == nil || err != nil || !enabled {
		writeOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "applications cannot sign in to this platform at the moment")
		return
	}
	now := a.now()
	var seed string
	var tok *APIToken
	var expires time.Time
	switch form.Get("grant_type") {
	case "authorization_code":
		seed = newSessionToken()
		sum := sha256.Sum256([]byte(form.Get("code_verifier")))
		tok, expires, err = a.Repo.RedeemOAuthCode(r.Context(), OAuthRedemption{
			CodeHash: hashAPIToken(form.Get("code")), ClientID: form.Get("client_id"), RedirectURI: form.Get("redirect_uri"),
			CodeChallenge: base64.RawURLEncoding.EncodeToString(sum[:]),
		}, nextOAuthTokens(key, seed).hashes(now), now)
	case "refresh_token":
		seed = form.Get("refresh_token")
		tok, expires, err = a.Repo.RefreshOAuthGrant(r.Context(), hashAPIToken(seed), form.Get("client_id"),
			nextOAuthTokens(key, seed).hashes(now), oauthRetryWindow, now)
	default:
		refuse("unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
		return
	}
	switch {
	case errors.Is(err, ErrOAuthReplayed):
		a.auditEntry(r, AuditEntry{Actor: anonymousActor, Action: "account.app.replayed", Payload: auditPayload(map[string]any{"prefix": tok.Prefix})})
		refuse("invalid_grant", "the code or refresh token was used before, so this sign-in has been revoked")
		return
	case errors.Is(err, ErrNotFound):
		refuse("invalid_grant", "the code or refresh token is not valid any more")
		return
	case err != nil:
		asAPIError(r, err)
		writeOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the sign-in cannot be checked at the moment")
		return
	}
	next := nextOAuthTokens(key, seed)
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": next.access, "token_type": "Bearer", "expires_in": int(expires.Sub(now).Seconds()),
		"refresh_token": next.refresh, "scope": tok.Scope,
	})
}

type oauthTokens struct{ access, refresh string }

// nextOAuthTokens derives a pair from the refresh token it replaces, so a client that lost the answer gets the same pair again.
func nextOAuthTokens(key []byte, seed string) oauthTokens {
	derive := func(kind string) string {
		return base64.RawURLEncoding.EncodeToString(keyedSum(key, kind, seed))
	}
	return oauthTokens{access: oauthAccessPrefix + derive("access"), refresh: oauthRefreshPrefix + derive("refresh")}
}

func (t oauthTokens) hashes(now time.Time) OAuthTokenHashes {
	return OAuthTokenHashes{Access: hashAPIToken(t.access), AccessExpiresAt: now.Add(oauthAccessLife), Refresh: hashAPIToken(t.refresh)}
}
