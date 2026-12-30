package api

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

var (
	ErrNotFound              = errors.New("not found")
	ErrConflict              = errors.New("conflict")
	ErrServerExists          = errors.New("server already exists")
	ErrQuotaExceeded         = errors.New("server quota exhausted")
	ErrCPUQuotaRequired      = errors.New("the owner has a total CPU quota, so the server needs a specific CPU limit instead of unlimited")
	ErrResizeAdminOnly       = errors.New("only a platform administrator can raise the CPU, memory or storage of a server without an owner")
	ErrResizeNoQuota         = errors.New("the server's owner has no quota, so only a platform administrator can raise its CPU, memory or storage")
	ErrLinkCodeInvalid       = errors.New("link code invalid or expired")
	ErrConsoleUnavailable    = errors.New("server console is unavailable")
	ErrConsoleNotRunning     = errors.New("server is not accepting console input")
	ErrConsoleOutcomeUnknown = errors.New("console command outcome is unknown")
	// ErrOTPInvalid conceals whether the code is unknown or the guess is wrong.
	ErrOTPInvalid = errors.New("email code invalid or expired")
	ErrOTPLocked  = errors.New("email code locked: too many attempts")
	// ErrOTPAccountLocked rejects even correct codes until the account-purpose budget lock ends.
	ErrOTPAccountLocked        = errors.New("email codes locked for this account: too many wrong codes")
	ErrPasskeyChallengeInvalid = errors.New("passkey challenge invalid or expired")
	// ErrLastPasskey protects an unverified account's last durable login factor.
	ErrLastPasskey         = errors.New("cannot remove the only passkey of an account without a verified email")
	ErrLastLoginMethod     = errors.New("cannot unlink the only Minecraft account without a passkey or verified email")
	ErrPlayerBindForbidden = errors.New("bind code belongs to a staff account")
	// ErrPlayerAccountRetired means the account is soft-deleted or disabled; the code is not consumed.
	ErrPlayerAccountRetired = errors.New("player account is retired or disabled")
	// ErrPlayerNotLinked means no account holds the Minecraft account and none was to be created; the code is not consumed.
	ErrPlayerNotLinked = errors.New("no account is linked to that Minecraft account")
	// ErrEmailTaken leaves the verification code unconsumed.
	ErrEmailTaken               = errors.New("email already verified on another account")
	ErrTooManyPasskeyChallenges = errors.New("too many passkey login challenges in flight")
	// ErrNotStopped means the server is not fully stopped: desiredState is not Stopped, or the pod still holds the volume (phase Stopping).
	ErrNotStopped            = errors.New("server is not stopped")
	ErrMaintenanceInProgress = errors.New("world maintenance in progress")
)

type MaintenanceBusyError struct{ Kind string }

func (e *MaintenanceBusyError) Error() string {
	return "world maintenance in progress: " + e.Kind
}

func (e *MaintenanceBusyError) Is(target error) bool { return target == ErrMaintenanceInProgress }

// QuotaExceededError names every cap the refused change would pass.
type QuotaExceededError struct{ Over []QuotaExcess }

func (e *QuotaExceededError) Error() string { return ErrQuotaExceeded.Error() }

func (e *QuotaExceededError) Is(target error) bool { return target == ErrQuotaExceeded }

// OTPAccountLockedError.JustLocked is true only for the attempt that exhausted the budget.
type OTPAccountLockedError struct {
	Until      time.Time
	JustLocked bool
}

func (e *OTPAccountLockedError) Error() string {
	return ErrOTPAccountLocked.Error() + " until " + e.Until.UTC().Format(time.RFC3339)
}

func (e *OTPAccountLockedError) Is(target error) bool { return target == ErrOTPAccountLocked }

type apiError struct {
	status int
	code   string
	msg    string
	wait   time.Duration // sent as Retry-After, rounded up to whole seconds
	over   []QuotaExcess // sent beside the error when a quota refuses the request

	approval *approvalTicket // sent beside the error when the key's owner has to approve the request first
}

func (e *apiError) Error() string { return e.msg }

func (e *apiError) retryAfter(d time.Duration) *apiError {
	c := *e
	c.wait = d
	return &c
}

// exceeding adds the caps that err names, if any.
func (e *apiError) exceeding(err error) *apiError {
	var quota *QuotaExceededError
	if !errors.As(err, &quota) {
		return e
	}
	c := *e
	c.over = quota.Over
	return &c
}

func newError(status int, code, format string, a ...any) *apiError {
	return &apiError{status: status, code: code, msg: fmt.Sprintf(format, a...)}
}

var (
	errUnauthorized    = newError(http.StatusUnauthorized, "unauthorized", "authentication required")
	errAuthUnavailable = newError(http.StatusServiceUnavailable, "auth_unavailable",
		"authentication is temporarily unavailable; retry shortly")
	errPlatformUnavailable = newError(http.StatusServiceUnavailable, "platform_unavailable",
		"a part of the platform is not responding, usually because it is restarting; retry in a few seconds, and check first whether a change you sent was already made").retryAfter(5 * time.Second)
	errForbidden   = newError(http.StatusForbidden, "forbidden", "not permitted")
	errWrongCaller = newError(http.StatusForbidden, "wrong_caller", "this token's caller may not use this route")
	errBadRequest  = newError(http.StatusBadRequest, "bad_request", "invalid request")
	errNoBackup    = newError(http.StatusNotFound, "no_backup", "no matching backup exists")
	errLoginOwner  = newError(http.StatusForbidden, "login_owner_only",
		"only the Owner may change the login space's files, restore its backups or edit its startup settings")
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// asAPIError logs the cause of other errors under request_id and answers them without it.
func asAPIError(r *http.Request, err error) *apiError {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	if ae := worldNodeError(err); ae != nil {
		return ae
	}
	if isInvalidText(err) {
		return newError(http.StatusBadRequest, "bad_request", "the request contains text that is not valid UTF-8 or holds a NUL character")
	}
	if errors.Is(err, ErrConflict) {
		return newError(http.StatusConflict, "conflict", "conflict")
	}
	kind, answer := "unmapped error", newError(http.StatusInternalServerError, "internal", "internal error")
	switch {
	case platformUnavailable(err):
		kind, answer = "platform unavailable", errPlatformUnavailable
	case errors.Is(err, context.Canceled):
		kind = "request cancelled"
	}
	log.Printf("api: %s %s: %s (request_id=%s): %v",
		r.Method, loggedPath(r), kind, requestIDFromContext(r.Context()), err)
	return answer
}

// platformUnavailable reports that the Kubernetes API or the database did not answer, which can end by itself.
func platformUnavailable(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		s := status.Status()
		// A Kubernetes API that has just started refuses felis-api's own account until it has read the accounts and roles.
		starting := s.Code == http.StatusUnauthorized ||
			s.Code == http.StatusForbidden && strings.Contains(s.Message, `is forbidden: User "system:serviceaccount:`)
		return starting || s.Code >= http.StatusInternalServerError || s.Code == http.StatusTooManyRequests
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// Connection failures, exhausted resources and a server that starts or stops.
		return strings.HasPrefix(pgErr.Code, "08") || strings.HasPrefix(pgErr.Code, "53") || strings.HasPrefix(pgErr.Code, "57P")
	}
	return connectionFailed(err)
}

// connectionFailed names its types because net.Error also matches the errors of local files.
func connectionFailed(err error) bool {
	var request *url.Error
	var connection *net.OpError
	var lookup *net.DNSError
	return errors.As(err, &request) || errors.As(err, &connection) || errors.As(err, &lookup) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, io.ErrUnexpectedEOF)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	ae := asAPIError(r, err)
	if ae.wait > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(int64((ae.wait+time.Second-1)/time.Second), 10))
	}
	body := map[string]any{
		"error": map[string]string{
			"code":       ae.code,
			"message":    ae.msg,
			"request_id": requestIDFromContext(r.Context()),
		},
	}
	if len(ae.over) > 0 {
		body["over"] = ae.over
	}
	if ae.approval != nil {
		body["approval"] = ae.approval
	}
	writeJSON(w, ae.status, body)
}
