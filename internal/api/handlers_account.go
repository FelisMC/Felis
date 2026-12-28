package api

import (
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Link codes originate from verified in-game UUIDs; the authenticated web user consumes the code to bind the account.

const (
	LinkCodeTTL = 10 * time.Minute
	// LinkCodeAlphabet omits ambiguous characters and has 32 symbols, so byte-modulo sampling is uniform.
	LinkCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	LinkCodeLen      = 8

	// authSource records the verified game authentication source at mint time and persists it when linking.
	authSourceMojang     = "mojang"
	authSourceThirdParty = "thirdparty"
)

// CallerMod is a game server outside the cluster; its codes never sign in to an account that already exists.
const CallerMod Caller = "mod"

func validAuthSource(s string) bool {
	return s == authSourceMojang || s == authSourceThirdParty
}

// errBadMCUUID maps malformed UUIDs to a client error before Postgres rejects them.
var errBadMCUUID = newError(http.StatusBadRequest, "bad_mc_uuid",
	"mc_uuid must be a UUID, such as 069a79f4-44e9-4726-a5be-fca90e38aaf5")

// parseMCUUID returns the canonical lowercase hyphenated spelling used by Postgres.
func parseMCUUID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", newError(http.StatusBadRequest, "bad_request", "mc_uuid is required")
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return "", errBadMCUUID
	}
	return id.String(), nil
}

// deriveAuthSource recognizes Felis-nano's UUIDv3 third-party rewrite; other UUIDs default to Mojang.
func deriveAuthSource(mcUUID string) string {
	hex := strings.ReplaceAll(mcUUID, "-", "")
	if len(hex) != 32 {
		return authSourceMojang
	}
	switch hex[12] {
	case '3':
		return authSourceThirdParty
	default:
		return authSourceMojang
	}
}

func newLinkCode() string {
	buf := make([]byte, LinkCodeLen)
	rand.Read(buf)
	for i, b := range buf {
		buf[i] = LinkCodeAlphabet[int(b)%len(LinkCodeAlphabet)]
	}
	return string(buf)
}

type createLinkCodeRequest struct {
	MCUUID     string `json:"mc_uuid"`
	AuthSource string `json:"auth_source"`
}

func (a *API) handleCreateLinkCode(w http.ResponseWriter, r *http.Request) {
	var req createLinkCodeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mcUUID, err := parseMCUUID(req.MCUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if callerFromContext(r.Context()) == CallerLimbo && !a.hasRecentJoined(mcUUID) {
		writeError(w, r, newError(http.StatusForbidden, "player_not_joined",
			"player must authenticate through the proxy before requesting a login-space bind code"))
		return
	}
	// Infer omitted sources, but reject unrecognized explicit values.
	authSource := req.AuthSource
	if authSource == "" {
		authSource = deriveAuthSource(mcUUID)
	}
	if !validAuthSource(authSource) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"auth_source must be %q or %q", authSourceMojang, authSourceThirdParty))
		return
	}
	code := newLinkCode()
	expiresAt := a.now().Add(LinkCodeTTL)
	create := a.Repo.CreateLinkCode
	if callerFromContext(r.Context()) == CallerMod {
		create = a.Repo.CreateLinkOnlyCode
	}
	if err := create(r.Context(), code, mcUUID, authSource, expiresAt); err != nil {
		writeError(w, r, err)
		return
	}
	resp := map[string]any{
		"code":       code,
		"expires_at": expiresAt.UTC(),
	}
	if u := a.panelURL(); u != "" {
		resp["panel_url"] = u + "/login?tab=bind"
	}
	writeJSON(w, http.StatusCreated, resp)
}

// handleLinkStatus polls the durable UUID binding without consuming a code or returning account details.
func (a *API) handleLinkStatus(w http.ResponseWriter, r *http.Request) {
	mcUUID, err := parseMCUUID(r.PathValue("mc_uuid"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	standing, err := a.standingByUUID(r.Context(), mcUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	// An unknown, unlinked or unconfirmed staff UUID means the player cannot be admitted yet.
	writeJSON(w, http.StatusOK, map[string]any{"linked": standing.userID != ""})
}

type linkVerifyRequest struct {
	Code string `json:"code"`
}

func (a *API) handleLinkVerify(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	var req linkVerifyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if code == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "code is required"))
		return
	}
	if ok, wait := a.linkVerifyGate().take(p.UserID); !ok {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited",
			"too many failed link attempts; try again shortly").retryAfter(wait))
		return
	}
	mcUUID, authSource, err := a.Repo.VerifyLinkCode(r.Context(), p.UserID, code, a.now())
	switch {
	case errors.Is(err, ErrLinkCodeInvalid):
		a.authFailure(r, "link_verify", "bad_code", nil)
		writeError(w, r, newError(http.StatusBadRequest, "invalid_code", "link code is invalid or expired"))
		return
	case errors.Is(err, ErrConflict):
		a.authFailure(r, "link_verify", "already_linked", nil)
		writeError(w, r, newError(http.StatusConflict, "already_linked",
			"that Minecraft account is already linked to another user"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	a.savePlayerName(r.Context(), mcUUID)
	a.auditDetail(r, "account.link", "", map[string]any{"mc_uuid": mcUUID, "auth_source": authSource})
	writeJSON(w, http.StatusOK, map[string]any{
		"linked": true, "mc_uuid": mcUUID, "auth_source": authSource,
	})
}

func (a *API) handleListMyLinks(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	links, err := a.Repo.ListUserLinks(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if links == nil {
		links = []LinkedAccount{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": links})
}

func (a *API) handleUnlinkMyAccount(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	mcUUID, err := parseMCUUID(r.PathValue("mc_uuid"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	ended, err := a.Repo.UnlinkOwnAccount(r.Context(), p.UserID, mcUUID, a.signInSupport(r.Context()), a.keptAccess(r, p))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found",
				"no linked account for this UUID"))
			return
		}
		if errors.Is(err, ErrLastLoginMethod) {
			writeError(w, r, newError(http.StatusConflict, "last_login_method",
				"unlinking your only Minecraft account would leave no sign-in method; verify an email or add a passkey first "+
					"(an authenticator also counts unless your username is this Minecraft UUID)"))
			return
		}
		writeError(w, r, err)
		return
	}
	a.audit(r, "account.unlink", mcUUID)
	countSecurityRevocations(ended)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mc_uuid": mcUUID})
}

// handleLinkStart reports status only; the web cannot mint codes for an unverified game UUID.
func (a *API) handleLinkStart(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	linked, err := a.Repo.IsLinked(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"linked": linked,
		"instructions": "Run /link in-game to receive a one-time code, then submit it to " +
			"POST /api/v1/account/link/verify.",
	})
}
