package api

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"felis.lolicon.best/internal/metrics"
)

func (a *API) handleListUsers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset := pageParams(q)
	opts := ListUsersOpts{
		Query:  q.Get("query"),
		Role:   q.Get("role"),
		Hidden: q.Get("disabled"),
		Limit:  limit,
		Offset: offset,
	}

	users, total, err := a.Repo.ListUsers(r.Context(), opts)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if users == nil {
		users = []UserView{}
	}

	writeJSON(w, http.StatusOK, map[string]any{"users": users, "total": total})
}

func (a *API) handleGetUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}
	d, err := a.Repo.UserDetail(r.Context(), id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
			return
		}
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

type createUserRequest struct {
	Username string `json:"username"`
	Email    string `json:"email,omitempty"`
	Role     string `json:"role"`
}

func (a *API) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}

	var body createUserRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}

	if err := validateUsername(body.Username); err != nil {
		writeError(w, r, err)
		return
	}

	if !isAssignableRole(body.Role) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"role must be 'admin' or 'user', got %q", body.Role))
		return
	}
	body.Email = strings.TrimSpace(body.Email)
	if body.Email != "" && !looksLikeEmail(body.Email) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_email", "a valid email is required"))
		return
	}

	u, err := a.Repo.CreateUser(r.Context(), CreateUserInput(body), p.Email)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			writeError(w, r, newError(http.StatusConflict, "already_exists",
				"username %q is already taken", body.Username))
			return
		}
		writeError(w, r, err)
		return
	}

	a.auditDetail(r, "user.create", u.ID, map[string]any{"username": u.Username, "role": u.Role})
	writeJSON(w, http.StatusCreated, u)
}

// patchUserRequest uses nil for absent fields and pointers to empty values for explicit clearing.
type patchUserRequest struct {
	Username *string `json:"username,omitempty"`
	Email    *string `json:"email,omitempty"`
	Role     *string `json:"role,omitempty"`
}

const (
	codeSelfProtected  = "self_protected"
	codeOwnerProtected = "owner_protected"
)

func (a *API) handlePatchUser(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}

	var body patchUserRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}

	if body.Username == nil && body.Email == nil && body.Role == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"patch must set at least one field"))
		return
	}

	if body.Role != nil && id == p.UserID && *body.Role != p.Role {
		writeError(w, r, newError(http.StatusForbidden, codeSelfProtected,
			"cannot change your own role"))
		return
	}

	before, err := a.Repo.UserDetail(r.Context(), id)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	// Only local break-glass recovery may demote the owner; profile edits remain allowed.
	if body.Role != nil && !isOwnerRole(*body.Role) && isOwnerRole(before.Role) {
		writeError(w, r, newError(http.StatusForbidden, codeOwnerProtected,
			"the owner account's role cannot be changed from the panel"))
		return
	}

	if body.Username != nil {
		if err := validateUsername(*body.Username); err != nil {
			writeError(w, r, err)
			return
		}
	}
	if body.Role != nil && !isAssignableRole(*body.Role) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"role must be 'admin' or 'user', got %q", *body.Role))
		return
	}
	if body.Email != nil && *body.Email != before.Email {
		if id == p.UserID && before.EmailVerified {
			writeError(w, r, newError(http.StatusForbidden, codeSelfProtected,
				"change your own verified email address on your account page"))
			return
		}
		*body.Email = strings.TrimSpace(*body.Email)
		if *body.Email != "" && !looksLikeEmail(*body.Email) {
			writeError(w, r, newError(http.StatusBadRequest, "bad_email", "a valid email is required"))
			return
		}
	}

	u, err := a.Repo.UpdateUser(r.Context(), id, UpdateUserInput(body), p.Email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
			return
		}
		if errors.Is(err, ErrConflict) {
			writeError(w, r, newError(http.StatusConflict, "already_exists",
				"username is already taken"))
			return
		}
		writeError(w, r, err)
		return
	}

	change := map[string]any{}
	if body.Username != nil {
		change["username_from"], change["username_to"] = before.Username, u.Username
	}
	if body.Email != nil {
		change["email_changed"] = true
	}
	if body.Role != nil {
		change["role_from"], change["role_to"] = before.Role, u.Role
	}
	a.auditUser(r, "user.patch", id, change)
	writeJSON(w, http.StatusOK, u)
}

func (a *API) requireLiveUser(w http.ResponseWriter, r *http.Request, id string) bool {
	d, err := a.Repo.UserDetail(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound), err == nil && d.DeletedAt != nil:
		writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
	case err != nil:
		writeError(w, r, err)
	default:
		return true
	}
	return false
}

// requireNotOwner admits only an existing account other than the Owner.
func (a *API) requireNotOwner(w http.ResponseWriter, r *http.Request, id, refusal string) bool {
	d, err := a.Repo.UserDetail(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
	case err != nil:
		writeError(w, r, err)
	case isOwnerRole(d.Role):
		writeError(w, r, newError(http.StatusForbidden, codeOwnerProtected, "%s", refusal))
	default:
		return true
	}
	return false
}

func (a *API) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}

	if id == p.UserID {
		writeError(w, r, newError(http.StatusForbidden, codeSelfProtected,
			"cannot delete your own account"))
		return
	}

	// Only local break-glass recovery may retire the owner identity.
	if !a.requireNotOwner(w, r, id, "the owner account cannot be deleted from the panel") {
		return
	}
	if err := a.Repo.DeleteUser(r.Context(), id, p.Email, a.takeDownDeletedUserServer); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
			return
		}
		writeError(w, r, err)
		return
	}

	a.auditUser(r, "user.delete", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (a *API) takeDownDeletedUserServer(ctx context.Context, name string) error {
	if a.Cluster == nil {
		return nil
	}
	info, err := a.Cluster.GetServer(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var stopErr error
	if !info.ReaperExempt {
		stopErr = a.stopForRetirement(ctx, name, info.DesiredState)
	}
	return errors.Join(stopErr, a.Cluster.ClearOwnerSettings(ctx, name, info.UID))
}

func (a *API) handleDisableUser(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}

	if id == p.UserID {
		writeError(w, r, newError(http.StatusForbidden, codeSelfProtected,
			"cannot disable your own account"))
		return
	}

	var body struct {
		Disabled *bool `json:"disabled"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.Disabled == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "disabled is required"))
		return
	}
	disabled := *body.Disabled

	// Disabling the owner revokes its sessions, so the panel permits only re-enabling it.
	if disabled && !a.requireNotOwner(w, r, id, "the owner account cannot be disabled from the panel") {
		return
	}

	if err := a.Repo.SetUserDisabled(r.Context(), id, disabled); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
			return
		}
		writeError(w, r, err)
		return
	}

	action := "user.enable"
	if disabled {
		action = "user.disable"
	}
	a.auditUser(r, action, id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "disabled": disabled})
}

func (a *API) handleGetQuotas(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}
	v, err := a.Repo.GetQuotas(r.Context(), id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
			return
		}
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *API) handleSetQuotas(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}

	var body QuotaInput
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}

	// Quota writes replace all four caps; an empty body clears them all.
	for _, f := range []struct {
		name string
		v    *int
	}{
		{"max_servers", body.MaxServers},
		{"max_cpu_milli", body.MaxCPUMilli},
		{"max_memory_mb", body.MaxMemoryMB},
		{"max_storage_gb", body.MaxStorageGB},
	} {
		if f.v != nil && (*f.v < 0 || *f.v > math.MaxInt32) {
			writeError(w, r, newError(http.StatusBadRequest, "invalid_quota",
				"%s must be a whole number from 0 to 2147483647, or null for unlimited", f.name))
			return
		}
	}

	v, err := a.Repo.SetQuotas(r.Context(), id, body, p.Email)
	if err != nil {
		writeQuotaError(w, r, err)
		return
	}

	a.auditUser(r, "user.set_quotas", id, map[string]any{
		"max_servers": body.MaxServers, "max_cpu_milli": body.MaxCPUMilli,
		"max_memory_mb": body.MaxMemoryMB, "max_storage_gb": body.MaxStorageGB,
	})
	writeJSON(w, http.StatusOK, v)
}

func writeQuotaError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
	case errors.Is(err, ErrConflict):
		writeError(w, r, newError(http.StatusConflict, "conflict", "the user's quota changed; reload before saving"))
	default:
		writeError(w, r, err)
	}
}

func (a *API) handleClearQuotas(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}
	v, err := a.Repo.ClearQuotas(r.Context(), id, r.URL.Query().Get("revision"))
	if err != nil {
		writeQuotaError(w, r, err)
		return
	}
	a.auditUser(r, "user.clear_quotas", id, nil)
	writeJSON(w, http.StatusOK, v)
}

func (a *API) handleListUserSessions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}
	if !a.requireLiveUser(w, r, id) {
		return
	}
	sessions, err := a.Repo.ListUserSessions(r.Context(), id, a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if sessions == nil {
		sessions = []SessionView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (a *API) handleRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}
	if !a.requireLiveUser(w, r, id) {
		return
	}

	if err := a.Repo.RevokeAllUserSessions(r.Context(), id); err != nil {
		writeError(w, r, err)
		return
	}

	metrics.SessionsRevokedTotal.WithLabelValues("admin").Inc()
	a.auditUser(r, "user.revoke_sessions", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleRevokeUserSession(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	id := r.PathValue("id")
	tokenHash := r.PathValue("hash")
	if id == "" || tokenHash == "" {
		writeError(w, r, errBadRequest)
		return
	}

	if err := a.Repo.RevokeUserSession(r.Context(), id, tokenHash); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "session_not_found",
				"that session has already ended or does not belong to this user"))
			return
		}
		writeError(w, r, err)
		return
	}

	metrics.SessionsRevokedTotal.WithLabelValues("admin").Inc()
	a.auditUser(r, "user.revoke_session", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleUnbindUserPasskeys is idempotent and preserves other login methods; session revocation alone cannot remove compromised passkeys.
func (a *API) handleUnbindUserPasskeys(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, r, errBadRequest)
		return
	}
	if id == p.UserID {
		writeError(w, r, newError(http.StatusForbidden, codeSelfProtected,
			"remove your own passkeys on your account page"))
		return
	}
	if !a.requireLiveUser(w, r, id) {
		return
	}

	if err := a.Repo.DeleteAllPasskeyCredentialsForUser(r.Context(), id); err != nil {
		writeError(w, r, err)
		return
	}

	a.auditUser(r, "user.unbind_passkeys", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleRemoveUserTOTP is idempotent and, like handleUnbindUserPasskeys, leaves live sessions alone.
func (a *API) handleRemoveUserTOTP(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	id := r.PathValue("id")
	if id == p.UserID {
		writeError(w, r, newError(http.StatusForbidden, codeSelfProtected,
			"replace or remove your own authenticator app on your account page"))
		return
	}
	if !a.requireLiveUser(w, r, id) {
		return
	}
	if err := a.Repo.DeleteTOTP(r.Context(), id); err != nil {
		writeError(w, r, err)
		return
	}
	a.auditUser(r, "user.remove_totp", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

const userSetupLinkTTL = 24 * time.Hour

// handleUserSetupLink mints a one-time link that signs the user in to add a sign-in method; the Owner's own comes from the host.
func (a *API) handleUserSetupLink(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	d, err := a.Repo.UserDetail(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	if isOwnerRole(d.Role) {
		writeError(w, r, newError(http.StatusConflict, "owner_setup_on_host", "the Owner's setup link is minted on the host with sudo felis setup-link -new-link"))
		return
	}
	if d.Disabled || d.DeletedAt != nil {
		writeError(w, r, newError(http.StatusConflict, "user_inactive", "the account is disabled or deleted"))
		return
	}
	allowed, err := a.panelPortalAllowed(r.Context(), d.ID, d.Role)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !allowed {
		writeError(w, r, newError(http.StatusConflict, "team_mode_not_admitted",
			"in team mode the account can sign in only as an admin or a server's owner or collaborator"))
		return
	}
	token := newSessionToken()
	expires := a.now().Add(userSetupLinkTTL)
	if err := a.Repo.CreateSetupToken(r.Context(), hashCookie(token), d.ID, expires); err != nil {
		writeError(w, r, err)
		return
	}
	base := a.panelURL()
	if staffRole(d.Role) {
		base = a.adminURL()
	}
	link := ""
	if base != "" {
		link = base + "/setup#" + url.Values{"token": {token}}.Encode()
	}
	a.auditUser(r, "user.setup_link", d.ID, nil)
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "url": link, "expires_at": expires})
}

func (a *API) handleUnlinkAccount(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	userID := r.PathValue("id")
	if userID == "" {
		writeError(w, r, errBadRequest)
		return
	}
	mcUUID, err := parseMCUUID(r.PathValue("mc_uuid"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	if err := a.Repo.UnlinkAccount(r.Context(), userID, mcUUID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found",
				"no linked account for this UUID"))
			return
		}
		writeError(w, r, err)
		return
	}

	a.auditUser(r, "user.unlink_account", userID, map[string]any{"mc_uuid": mcUUID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mc_uuid": mcUUID})
}

func (a *API) handleLinkAccount(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	userID := r.PathValue("id")
	if userID == "" {
		writeError(w, r, errBadRequest)
		return
	}

	var body linkAccountRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	mcUUID, authSource, err := a.inGameIdentity(r.Context(), body)
	if err != nil {
		writeError(w, r, err)
		return
	}

	if err := a.Repo.LinkAccount(r.Context(), userID, mcUUID, authSource); err != nil {
		if errors.Is(err, ErrConflict) {
			writeError(w, r, newError(http.StatusConflict, "already_linked",
				"this UUID is already linked to a different user"))
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found", "user not found"))
			return
		}
		writeError(w, r, err)
		return
	}

	a.savePlayerName(r.Context(), mcUUID)
	a.auditUser(r, "user.link_account", userID, map[string]any{"mc_uuid": mcUUID, "auth_source": authSource})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"mc_uuid":     mcUUID,
		"auth_source": authSource,
	})
}

// linkAccountRequest names the player by the in-game UUID, or by source and player.
type linkAccountRequest struct {
	MCUUID     string `json:"mc_uuid"`
	AuthSource string `json:"auth_source"`
	Source     string `json:"source"`
	Player     string `json:"player"`
}

func (a *API) inGameIdentity(ctx context.Context, req linkAccountRequest) (mcUUID, authSource string, err error) {
	if req.Source != "" {
		return a.sourceIdentity(ctx, req.Source, req.Player)
	}
	mcUUID, err = parseMCUUID(req.MCUUID)
	if err != nil {
		return "", "", err
	}
	derived := deriveAuthSource(mcUUID)
	switch req.AuthSource {
	case "", derived:
		return mcUUID, derived, nil
	case authSourceMojang:
		return mcUUID, authSourceMojang, nil
	case authSourceThirdParty:
		return "", "", newError(http.StatusBadRequest, "not_in_game_uuid",
			"a third-party player has a version 3 UUID in game; send source and player to link by the profile of the source")
	default:
		return "", "", newError(http.StatusBadRequest, "bad_request",
			"auth_source must be %q or %q", authSourceMojang, authSourceThirdParty)
	}
}

func (a *API) sourceIdentity(ctx context.Context, source, player string) (mcUUID, authSource string, err error) {
	sources, err := a.currentAuthSources(ctx)
	if err != nil {
		return "", "", err
	}
	src, found := findAuthSourceByTag(sources, source)
	if !found {
		return "", "", errAuthSourceUnknown
	}
	profile, err := resolvePlayer(ctx, src, strings.TrimSpace(player))
	if err != nil {
		return "", "", err
	}
	return profile.MCUUID, profile.AuthSource, nil
}

func validateUsername(name string) error {
	if len(name) == 0 || len(name) > 32 {
		return newError(http.StatusBadRequest, "bad_username",
			"username must be 1–32 characters")
	}
	if strings.TrimSpace(name) != name {
		return newError(http.StatusBadRequest, "bad_username",
			"username must not contain leading or trailing whitespace")
	}
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.':
		default:
			return newError(http.StatusBadRequest, "bad_username",
				"username contains invalid character %q", c)
		}
	}
	return nil
}
