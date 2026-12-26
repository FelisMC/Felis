package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/randid"
)

// Staff op-login requires a mailbox code and approval from an in-game staff identity.

// otpPurposeOpLogin isolates staff codes from player-login and onboarding codes.
const otpPurposeOpLogin = "op_login"

type opLoginStartRequest struct {
	Email string `json:"email"`
}

func (a *API) createOpLoginRecord(r *http.Request, u *StaffUser, expiresAt time.Time) (string, error) {
	origin := ""
	if addr := a.clientIP(r); addr.IsValid() {
		origin = addr.String()
	}
	id := randid.Hex(16)
	err := a.Repo.CreateOpLoginRequest(r.Context(), NewOpLoginRequest{
		ID: id, UserID: u.ID, Email: u.Email, ExpiresAt: expiresAt,
		ClientIP: origin, UserAgent: truncateUTF8(r.UserAgent(), maxSessionUserAgent),
	})
	return id, err
}

func (a *API) issueOpLoginOTP(r *http.Request, u *StaffUser, expiresAt time.Time, releaseCooldown func()) error {
	code, err := newEmailOTP()
	if err != nil {
		return err
	}
	// Deliver to the stored address; lookup is case-insensitive.
	if err := a.Repo.AddLoginEmailOTP(r.Context(), randid.Hex(16), u.ID, u.Email, otpCodeHash(code), otpPurposeOpLogin, a.now(), expiresAt); err != nil {
		return err
	}
	return a.enqueueUnauthOTP(r, u, code, "auth.op_login.otp_sent", releaseCooldown, "op_login")
}

func (a *API) opLoginCooldownKeys(r *http.Request, email string) (emailKey, clientKey string) {
	emailKey = "oplogin:email:" + strings.ToLower(email)
	return emailKey, emailKey + ":" + a.clientIP(r).String()
}

// handleOpLoginStart preserves existing codes and returns indistinguishable responses for unknown or non-staff addresses.
func (a *API) handleOpLoginStart(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req opLoginStartRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	email := strings.TrimSpace(req.Email)
	if !looksLikeEmail(email) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "a valid email is required"))
		return
	}
	// Check the unauthenticated mail budget before resolving the address so every address receives the same 429.
	if err := a.checkUnauthMailBudget(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}

	// Reserve before lookup so every address answers alike: one request per address and client a minute, one mailed code per address a minute.
	emailKey, clientKey := a.opLoginCooldownKeys(r, email)
	lim := a.otpLimiter()
	emailAt, fresh := lim.reserve(emailKey, otpResendCooldown)
	clientAt, ok := lim.reserve(clientKey, otpResendCooldown)
	committed := false
	defer func() {
		if committed {
			return
		}
		if ok {
			lim.release(clientKey, clientAt)
		}
		if fresh {
			lim.release(emailKey, emailAt)
		}
	}()
	if !ok {
		writeError(w, r, newError(http.StatusTooManyRequests, "rate_limited", "an operator login was just requested from here; retry shortly").
			retryAfter(clientAt.Add(otpResendCooldown).Sub(a.now())))
		return
	}
	expiresAt := emailAt.Add(otpTTL)
	if fresh {
		if err := a.takeUnauthSourceMail(r); err != nil {
			writeError(w, r, err)
			return
		}
	}

	// Unknown addresses retain the cooldown and receive a random, unpersisted handle to prevent enumeration.
	neutral := func() {
		committed = true
		writeJSON(w, http.StatusAccepted, map[string]any{"request_id": randid.Hex(16), "expires_at": expiresAt.UTC()})
	}

	u, err := a.Repo.UserByEmail(r.Context(), email)
	if errors.Is(err, ErrNotFound) {
		a.authFailure(r, "op_login", "no_account", nil)
		neutral()
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !staffRole(u.Role) {
		a.authFailure(r, "op_login", "not_staff", u)
		neutral()
		return
	}
	devID, _ := a.knownDeviceID(r, u.ID)
	until, err := a.Repo.OTPLockedUntil(r.Context(), u.ID, otpPurposeOpLogin, devID, a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !until.IsZero() {
		neutral()
		return
	}

	id, err := a.createOpLoginRecord(r, u, expiresAt)
	if err != nil {
		writeError(w, r, err)
		return
	}
	// Inside the address cooldown the code already mailed still finishes this request.
	if fresh {
		if err := a.issueOpLoginOTP(r, u, expiresAt, func() { lim.release(emailKey, emailAt) }); err != nil {
			writeError(w, r, err)
			return
		}
	} else {
		a.auditAccount(r, u, "auth.op_login.requested", "")
	}
	committed = true
	writeJSON(w, http.StatusAccepted, map[string]any{"request_id": id, "expires_at": expiresAt.UTC()})
}

// handleOpLoginStatus returns approved:false for unknown, expired, denied or consumed requests.
func (a *API) handleOpLoginStatus(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
		return
	}
	id := r.PathValue("id")
	approved := false
	switch req, err := a.Repo.OpLoginRequestByID(r.Context(), id); {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		writeError(w, r, err)
		return
	default:
		approved = req.Status == opLoginStatusApproved && !req.Consumed && req.ExpiresAt.After(a.now())
	}
	writeJSON(w, http.StatusOK, map[string]any{"approved": approved})
}

type opLoginStatus string

const (
	opLoginStatusPending  opLoginStatus = "pending"
	opLoginStatusApproved opLoginStatus = "approved"
)

type opLoginFinishRequest struct {
	RequestID string `json:"request_id"`
	Code      string `json:"code"`
}

func (a *API) consumeOpLoginFactors(w http.ResponseWriter, r *http.Request, requestID, code string, now time.Time) (*OpLoginRequest, bool) {
	invalid := newError(http.StatusBadRequest, "op_login_invalid",
		"this operator login could not be completed; restart the sign-in")

	loginReq, err := a.Repo.OpLoginRequestByID(r.Context(), requestID)
	if errors.Is(err, ErrNotFound) {
		a.authFailure(r, "op_login", "unknown_request", nil)
		writeError(w, r, invalid)
		return nil, false
	}
	if err != nil {
		writeError(w, r, err)
		return nil, false
	}
	// Check approval before consuming the code so an early submission can retry.
	if loginReq.Status != opLoginStatusApproved || loginReq.Consumed || !loginReq.ExpiresAt.After(now) {
		a.authFailure(r, "op_login", "not_approved", a.opLoginAccount(r, loginReq.UserID))
		writeError(w, r, invalid)
		return nil, false
	}
	// Recheck account status before consuming the code; the account may have been disabled since start.
	d, err := a.Repo.UserDetail(r.Context(), loginReq.UserID)
	if err != nil {
		writeError(w, r, err)
		return nil, false
	}
	if d.Disabled || d.DeletedAt != nil {
		a.authFailure(r, "op_login", "account_retired", a.opLoginAccount(r, loginReq.UserID))
		writeError(w, r, invalid)
		return nil, false
	}
	// A failed code attempt leaves the approved request available for retry.
	devID, _ := a.knownDeviceID(r, loginReq.UserID)
	switch err := a.Repo.ConsumeLoginEmailOTP(r.Context(), loginReq.UserID, otpPurposeOpLogin, devID, otpCodeHash(code), now); {
	case errors.Is(err, ErrOTPInvalid), errors.Is(err, ErrOTPLocked), errors.Is(err, ErrOTPAccountLocked):
		a.noteOTPLock(r, err, loginReq.UserID, otpPurposeOpLogin, devID)
		a.authFailure(r, "op_login", otpFailureReason(err), a.opLoginAccount(r, loginReq.UserID))
		if errors.Is(err, ErrOTPInvalid) {
			invalid = newError(http.StatusBadRequest, "op_login_code_invalid", "email code is invalid or expired")
		}
		writeError(w, r, invalid)
		return nil, false
	case err != nil:
		writeError(w, r, err)
		return nil, false
	}
	// The mailed code is spent, so the next sign-in may request another one at once.
	emailKey, clientKey := a.opLoginCooldownKeys(r, loginReq.Email)
	a.otpLimiter().forget(emailKey, clientKey)
	// Atomically consume the request so concurrent finishes cannot mint multiple sessions.
	switch err := a.Repo.ConsumeOpLoginRequest(r.Context(), requestID, now); {
	case errors.Is(err, ErrNotFound):
		writeError(w, r, invalid)
		return nil, false
	case err != nil:
		writeError(w, r, err)
		return nil, false
	}
	return loginReq, true
}

// handleOpLoginFinish requires both factors; only an approved request learns that its code was wrong, every other failure is uniform.
func (a *API) handleOpLoginFinish(w http.ResponseWriter, r *http.Request) {
	if !a.requireLocalAuth(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req opLoginFinishRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	requestID, code := strings.TrimSpace(req.RequestID), strings.TrimSpace(req.Code)
	if requestID == "" || code == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "request_id and code are required"))
		return
	}

	loginReq, ok := a.consumeOpLoginFactors(w, r, requestID, code, a.now())
	if !ok {
		return
	}
	// Recheck the staff role before minting a session, even for an approved request.
	u, err := a.Repo.UserByID(r.Context(), loginReq.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !staffRole(u.Role) {
		a.authFailure(r, "op_login", "not_staff", u)
		writeError(w, r, newError(http.StatusForbidden, "not_operator", "that account is not an operator"))
		return
	}
	if err := a.startCredentialSession(w, r, "op_login", u, SignInCredential{Email: loginReq.Email}); err != nil {
		writeError(w, r, err)
		return
	}
	a.refundSignInMail(r, u.ID)
	a.auditAccount(r, u, "auth.op_login", "")
	writeJSON(w, http.StatusOK, map[string]any{"user_id": u.ID, "role": u.Role})
}

// opLoginAccount falls back to the account ID when loading audit details fails.
func (a *API) opLoginAccount(r *http.Request, userID string) *StaffUser {
	if u, err := a.Repo.UserByID(r.Context(), userID); err == nil {
		return u
	}
	return &StaffUser{ID: userID}
}

func (a *API) handleOpLoginPending(w http.ResponseWriter, r *http.Request) {
	reqs, err := a.Repo.ListPendingOpLogins(r.Context(), a.now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(reqs))
	for _, req := range reqs {
		out = append(out, map[string]any{
			"request_id": req.ID,
			"username":   req.Username,
			"email":      maskEmail(req.Email),
			"client_ip":  req.ClientIP,
			"created_at": req.CreatedAt.UTC(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"pending": out})
}

// opLoginEmail gives the full address only to the platform Owner and to the account that signs in.
func opLoginEmail(req *OpLoginRequest, approver *StaffUser) string {
	if isOwnerRole(approver.Role) || approver.ID == req.UserID {
		return req.Email
	}
	return maskEmail(req.Email)
}

// opLoginApprover returns the same 403 for unlinked and non-staff game identities.
func (a *API) opLoginApprover(r *http.Request, mcUUID string) (*StaffUser, error) {
	notAdmin := newError(http.StatusForbidden, "not_admin", "only a linked administrator may approve an operator login")
	mcUUID, err := parseMCUUID(mcUUID)
	if err != nil {
		return nil, notAdmin
	}
	approverID, err := a.Repo.UserByMCUUID(r.Context(), mcUUID)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, notAdmin
	case err != nil:
		return nil, err
	}
	approver, err := a.Repo.UserByID(r.Context(), approverID)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, notAdmin
	case err != nil:
		return nil, err
	}
	if !staffRole(approver.Role) {
		return nil, notAdmin
	}
	confirmed, err := a.linkConfirmed(r.Context(), approverID, mcUUID)
	if err != nil {
		return nil, err
	}
	if !confirmed {
		return nil, newError(http.StatusForbidden, "link_unconfirmed",
			"this Minecraft identity was linked without an in-game code; confirm it with /link before approving sign-ins")
	}
	return approver, nil
}

// linkConfirmed reports whether an in-game bind code proved the link; mcUUID must be canonical.
func (a *API) linkConfirmed(ctx context.Context, userID, mcUUID string) (bool, error) {
	links, err := a.Repo.ListUserLinks(ctx, userID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(links, func(l LinkedAccount) bool { return l.MCUUID == mcUUID && l.Confirmed }), nil
}

// pendingOpLogin returns the same 404 for unknown, expired and consumed requests.
func (a *API) pendingOpLogin(r *http.Request, id string) (*OpLoginRequest, error) {
	notFound := newError(http.StatusNotFound, "op_login_not_found", "no pending operator login with that id")
	req, err := a.Repo.OpLoginRequestByID(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, notFound
	case err != nil:
		return nil, err
	}
	if req.Consumed || !req.ExpiresAt.After(a.now()) {
		return nil, notFound
	}
	switch req.Status {
	case opLoginStatusPending:
		return req, nil
	case opLoginStatusApproved:
		return nil, newError(http.StatusConflict, "op_login_already_approved", "that operator login is already approved")
	default:
		return nil, notFound
	}
}

// handleOpLoginShow requires a linked staff approver because the Velocity command is available to all players.
func (a *API) handleOpLoginShow(w http.ResponseWriter, r *http.Request) {
	approverUUID := strings.TrimSpace(r.URL.Query().Get("approver_uuid"))
	if approverUUID == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "approver_uuid is required"))
		return
	}
	approver, err := a.opLoginApprover(r, approverUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	req, err := a.pendingOpLogin(r, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"request_id": req.ID,
		"username":   req.Username,
		"email":      opLoginEmail(req, approver),
		"client_ip":  req.ClientIP,
		"user_agent": req.UserAgent,
		"created_at": req.CreatedAt.UTC(),
		"expires_at": req.ExpiresAt.UTC(),
	})
}

type opLoginApproveRequest struct {
	ApproverUUID string `json:"approver_uuid"`
	Username     string `json:"username"`
}

// handleOpLoginApprove permits self-approval; control of the in-game staff identity is the second factor.
func (a *API) handleOpLoginApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req opLoginApproveRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	approverUUID := strings.TrimSpace(req.ApproverUUID)
	typed := strings.TrimSpace(req.Username)
	if approverUUID == "" || typed == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "approver_uuid and username are required"))
		return
	}
	approver, err := a.opLoginApprover(r, approverUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	loginReq, err := a.pendingOpLogin(r, id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !strings.EqualFold(typed, loginReq.Username) {
		payload := auditPayload(map[string]any{"request_id": id, "typed_username": typed})
		a.auditEntry(r, AuditEntry{
			Actor: approver.Username, ActorUserID: approver.ID, Source: internalSource(r),
			Action: "auth.op_login.approve_mismatch", Payload: payload,
		})
		writeError(w, r, newError(http.StatusConflict, "op_login_mismatch",
			"that operator login is for a different account"))
		return
	}
	switch err := a.Repo.ApproveOpLogin(r.Context(), id, approver.ID, a.now()); {
	case errors.Is(err, ErrNotFound):
		// The request was approved, finished or expired since it was read.
		_, changed := a.pendingOpLogin(r, id)
		writeError(w, r, cmp.Or(changed, err))
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	payload := auditPayload(map[string]any{
		"request_id": id, "approver_user_id": approver.ID,
		"username": loginReq.Username, "client_ip": loginReq.ClientIP,
	})
	a.auditEntry(r, AuditEntry{
		Actor: approver.Username, ActorUserID: approver.ID, Source: internalSource(r),
		Action: "auth.op_login.approved", Payload: payload,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"approved": true, "username": loginReq.Username, "email": opLoginEmail(loginReq, approver),
	})
}
