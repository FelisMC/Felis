package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/randid"
)

// Migration transfers server ownership and retires the source; game links, email and passkeys remain with their accounts.

const (
	// otpPurposeMigrate isolates migration OTPs from onboarding and login codes.
	otpPurposeMigrate = "migrate_confirm"
	// passkeyPurposeMigrate isolates migration assertions from login challenges.
	passkeyPurposeMigrate = "passkey_migrate"
	migrateCodeTTL        = 10 * time.Minute
	migrateConfirmWindow  = 10 * time.Minute
)

type migrationState string

const (
	migrationStateInitiated  migrationState = "initiated"
	migrationStateConfirmed  migrationState = "confirmed"
	migrationStateCodeIssued migrationState = "code_issued"
)

// migrationStage resets expired codes and confirmations from another session or outside migrateConfirmWindow to initiated.
func migrationStage(m *MigrationView, session string, now time.Time) migrationState {
	switch migrationState(m.State) {
	case migrationStateInitiated:
		return migrationStateInitiated
	case migrationStateConfirmed:
		if m.ConfirmSession != session || m.ConfirmedAt == nil || !now.Before(m.ConfirmedAt.Add(migrateConfirmWindow)) {
			return migrationStateInitiated
		}
		return migrationStateConfirmed
	case migrationStateCodeIssued:
		if m.CodeExpiresAt == nil || !now.Before(*m.CodeExpiresAt) {
			return migrationStateInitiated
		}
		return migrationStateCodeIssued
	default:
		return migrationStateInitiated
	}
}

type migrateStartRequest struct {
	MCUUID string `json:"mc_uuid"`
}

// handleMigrateStart trusts the internal caller's verified game UUID; transfer still requires fresh web proof.
func (a *API) handleMigrateStart(w http.ResponseWriter, r *http.Request) {
	var req migrateStartRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mcUUID, err := parseMCUUID(req.MCUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	sourceUserID, err := a.Repo.UserByMCUUID(r.Context(), mcUUID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_linked",
				"this in-game identity is not linked to a Felis account"))
			return
		}
		writeError(w, r, err)
		return
	}
	source, err := a.Repo.UserByID(r.Context(), sourceUserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if staffRole(source.Role) {
		confirmed, err := a.linkConfirmed(r.Context(), sourceUserID, mcUUID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if !confirmed {
			writeError(w, r, newError(http.StatusForbidden, "link_unconfirmed",
				"this Minecraft identity was linked without an in-game code; confirm it with /link before migrating"))
			return
		}
	}
	if isOwnerRole(source.Role) {
		writeError(w, r, newError(http.StatusConflict, codeOwnerProtected,
			"the owner account cannot be migrated to another account"))
		return
	}
	if err := a.Repo.StartMigration(r.Context(), randid.Hex(16), sourceUserID, a.now()); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusConflict, "account_retired",
				"the linked account can no longer start a migration"))
			return
		}
		writeError(w, r, err)
		return
	}
	a.auditEntry(r, AuditEntry{
		Actor:  "mc:" + mcUUID,
		Source: internalSource(r),
		Action: "account.migrate.start",
	})
	writeJSON(w, http.StatusCreated, map[string]any{"started": true, "state": string(migrationStateInitiated)})
}

func (a *API) handleMigrateStatus(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	m, err := a.Repo.MigrationForSource(r.Context(), p.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{"active": false})
			return
		}
		writeError(w, r, err)
		return
	}
	stage := migrationStage(m, currentSessionHash(r), a.now())
	resp := map[string]any{"active": true, "state": string(stage)}
	switch stage {
	case migrationStateConfirmed:
		resp["confirm_factor"] = m.ConfirmFactor
		resp["confirm_expires_at"] = m.ConfirmedAt.Add(migrateConfirmWindow).UTC()
	case migrationStateCodeIssued:
		resp["confirm_factor"] = m.ConfirmFactor
		resp["target_user_id"] = m.TargetUserID
		resp["code_expires_at"] = m.CodeExpiresAt.UTC()
	}
	writeJSON(w, http.StatusOK, resp)
}

// requireInitiatedMigration writes the error response when returning ok=false.
func (a *API) requireInitiatedMigration(w http.ResponseWriter, r *http.Request, userID string) (*MigrationView, bool) {
	m, err := a.Repo.MigrationForSource(r.Context(), userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "no_migration",
				"no migration is in progress; start one in-game with /felis migrate"))
			return nil, false
		}
		writeError(w, r, err)
		return nil, false
	}
	if migrationStage(m, currentSessionHash(r), a.now()) != migrationStateInitiated {
		writeError(w, r, newError(http.StatusConflict, "already_confirmed",
			"this migration has already been confirmed"))
		return nil, false
	}
	return m, true
}

// passkeyMustConfirm reports an enrolled passkey on a host whose passkey verifier is running.
func (a *API) passkeyMustConfirm(ctx context.Context, userID string) (bool, error) {
	if a.Passkey == nil {
		return false, nil
	}
	creds, err := a.usablePasskeys(ctx, userID)
	if err != nil {
		return false, err
	}
	return len(creds) > 0, nil
}

// allowConfirmWithoutPasskey refuses weaker factors while a usable passkey is enrolled; false means the error response was written.
func (a *API) allowConfirmWithoutPasskey(w http.ResponseWriter, r *http.Request, userID string) bool {
	needPk, err := a.passkeyMustConfirm(r.Context(), userID)
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if needPk {
		writeError(w, r, newError(http.StatusConflict, "passkey_required",
			"this account has a passkey; confirm the migration with your passkey"))
		return false
	}
	return true
}

// confirmMigration records proof that the caller has already verified and answers the request.
func (a *API) confirmMigration(w http.ResponseWriter, r *http.Request, p *Principal, factor string) {
	switch err := a.Repo.ConfirmMigration(r.Context(), p.UserID, factor, currentSessionHash(r), a.now()); {
	case errors.Is(err, ErrConflict):
		writeError(w, r, newError(http.StatusConflict, "already_confirmed",
			"this migration has already been confirmed"))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	a.audit(r, "account.migrate.confirmed", "")
	writeJSON(w, http.StatusOK, map[string]any{"confirmed": true})
}

func (a *API) handleMigrateConfirmOTPStart(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	if _, ok := a.requireInitiatedMigration(w, r, p.UserID); !ok {
		return
	}
	if !a.allowConfirmWithoutPasskey(w, r, p.UserID) {
		return
	}
	if p.Email == "" || !p.EmailVerified {
		writeError(w, r, newError(http.StatusConflict, "no_step_up_factor",
			"this account has no verified email to confirm the migration; use an authenticator instead"))
		return
	}
	a.startStepUpOTP(w, r, p, otpPurposeMigrate, "migrate:confirm:", "account.migrate.confirm_otp_sent")
}

// handleMigrateConfirmOTPVerify consumes proof without changing the verified email address.
func (a *API) handleMigrateConfirmOTPVerify(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	var req stepUpOTPVerifyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "code is required"))
		return
	}
	if _, ok := a.requireInitiatedMigration(w, r, p.UserID); !ok {
		return
	}
	if !a.allowConfirmWithoutPasskey(w, r, p.UserID) {
		return
	}
	if !a.verifyStepUpOTP(w, r, p, otpPurposeMigrate, "migrate_confirm", code) {
		return
	}
	a.confirmMigration(w, r, p, "email_otp")
}

func (a *API) handleMigrateConfirmTOTP(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req totpCodeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if _, ok := a.requireInitiatedMigration(w, r, p.UserID); !ok {
		return
	}
	if !a.allowConfirmWithoutPasskey(w, r, p.UserID) {
		return
	}
	if !a.verifyStepUpTOTP(w, r, p, "totp-migrate", "migrate_totp", req.Code) {
		return
	}
	a.confirmMigration(w, r, p, "totp")
}

func (a *API) handleMigrateConfirmPasskeyBegin(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	if a.Passkey == nil {
		writeError(w, r, errPasskeyUnavailable)
		return
	}
	if _, ok := a.requireInitiatedMigration(w, r, p.UserID); !ok {
		return
	}
	a.beginStepUpPasskey(w, r, p, passkeyPurposeMigrate,
		"no passkey enrolled; confirm the migration with an authenticator or an email code")
}

func (a *API) handleMigrateConfirmPasskeyFinish(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	if a.Passkey == nil {
		writeError(w, r, errPasskeyUnavailable)
		return
	}
	var req stepUpPasskeyFinishRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if len(req.Assertion) == 0 {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "assertion is required"))
		return
	}
	if _, ok := a.requireInitiatedMigration(w, r, p.UserID); !ok {
		return
	}
	if !a.finishStepUpPasskey(w, r, p, passkeyPurposeMigrate, "migrate_passkey", req.Assertion) {
		return
	}
	a.confirmMigration(w, r, p, "passkey")
}

type migrateIssueCodeRequest struct {
	TargetUserID string `json:"target_user_id"`
}

// handleMigrateIssueCode binds the target and requires fresh proof from this session; only the code hash is stored.
func (a *API) handleMigrateIssueCode(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	var req migrateIssueCodeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	targetID := strings.TrimSpace(req.TargetUserID)
	if targetID == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "target_user_id is required"))
		return
	}
	if targetID == p.UserID {
		writeError(w, r, newError(http.StatusBadRequest, "invalid_target",
			"the target account must be different from the source"))
		return
	}
	m, err := a.Repo.MigrationForSource(r.Context(), p.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "no_migration",
				"no migration is in progress; start one in-game with /felis migrate"))
			return
		}
		writeError(w, r, err)
		return
	}
	session, now := currentSessionHash(r), a.now()
	if migrationStage(m, session, now) != migrationStateConfirmed {
		writeError(w, r, errMigrateNotConfirmed)
		return
	}
	// Validate target liveness before issuing the code to avoid a database constraint error.
	target, err := a.Repo.UserDetail(r.Context(), targetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusBadRequest, "target_not_found", "no account with that id"))
			return
		}
		writeError(w, r, err)
		return
	}
	if target.DeletedAt != nil || target.Disabled {
		writeError(w, r, newError(http.StatusBadRequest, "target_unavailable",
			"the target account is not available"))
		return
	}
	code := newLinkCode()
	expiresAt := now.Add(migrateCodeTTL)
	if err := a.Repo.IssueMigrationCode(r.Context(), p.UserID, targetID, session, otpCodeHash(code), now, expiresAt); err != nil {
		if errors.Is(err, ErrConflict) {
			writeError(w, r, errMigrateNotConfirmed)
			return
		}
		writeError(w, r, err)
		return
	}
	a.audit(r, "account.migrate.code_issued", targetID)
	a.notifyMigrateCodeIssued(r, verifiedEmail(p), target.Username, expiresAt)
	writeJSON(w, http.StatusCreated, map[string]any{"code": code, "expires_at": expiresAt.UTC()})
}

var errMigrateNotConfirmed = newError(http.StatusConflict, "not_confirmed",
	"confirm the migration on this browser first; a confirmation lasts 10 minutes")

// errMigrateQuotaExceeded leaves the code unspent so redemption can retry after a quota increase.
var errMigrateQuotaExceeded = newError(http.StatusForbidden, "migrate_quota_exceeded",
	"the servers this migration moves do not fit this account's quota; ask an admin to raise it, then redeem the same code again before it expires")

var errMigrateCPULimitRequired = newError(http.StatusForbidden, "migrate_cpu_limit_required",
	"this account has a total CPU quota and a server this migration moves has no CPU limit; set a CPU limit on that server, then redeem the same code again before it expires")

type migrateRedeemRequest struct {
	Code string `json:"code"`
}

// handleMigrateRedeem requires the named target's session and atomically transfers servers and retires the source.
func (a *API) handleMigrateRedeem(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	var req migrateRedeemRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if code == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "code is required"))
		return
	}
	redeemed, err := a.Repo.RedeemMigration(r.Context(), p.UserID, otpCodeHash(code), a.now())
	switch {
	case errors.Is(err, ErrLinkCodeInvalid):
		writeError(w, r, newError(http.StatusBadRequest, "invalid_code", "migrate code is invalid or expired"))
		return
	case errors.Is(err, ErrQuotaExceeded):
		writeError(w, r, errMigrateQuotaExceeded)
		return
	case errors.Is(err, ErrCPUQuotaRequired):
		writeError(w, r, errMigrateCPULimitRequired)
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	a.audit(r, "account.migrate.redeemed", redeemed.SourceUserID)
	for _, name := range redeemed.Servers {
		a.auditDetail(r, "server.migrate_owner", name, map[string]any{"owner_from": redeemed.SourceUserID, "owner_to": p.UserID})
	}
	a.notifyMigrateRedeemed(r, redeemed, p.Username)
	writeJSON(w, http.StatusOK, map[string]any{
		"migrated":      true,
		"servers_moved": len(redeemed.Servers),
		"servers":       redeemed.Servers,
	})
}
