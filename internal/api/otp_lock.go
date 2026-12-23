package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"felis.lolicon.best/internal/metrics"
)

// Public OTP endpoints conceal account locks as invalid codes; authenticated endpoints return lock expiry with 429.

type noticeSender interface {
	SendNotice(ctx context.Context, email, subject, body string) error
}

var otpDoorName = map[string][2]string{
	otpPurposeLogin:   {"邮箱验证码登录", "email-code sign-in"},
	otpPurposeOpLogin: {"管理员登录", "staff sign-in"},
}

func writeOTPAccountLocked(w http.ResponseWriter, r *http.Request, until, now time.Time) {
	writeError(w, r, newError(http.StatusTooManyRequests, "otp_account_locked",
		"too many wrong codes on this account; email codes work again after %s",
		until.UTC().Format(time.RFC3339)).retryAfter(max(until.Sub(now), time.Second)))
}

// noteOTPLock emits metrics, audit and notices only when JustLocked first exhausts the budget; failures cannot undo the lock.
func (a *API) noteOTPLock(r *http.Request, err error, userID, purpose, deviceID string) {
	var lock *OTPAccountLockedError
	if !errors.As(err, &lock) || !lock.JustLocked {
		return
	}
	metrics.OTPLockoutsTotal.WithLabelValues(purpose).Inc()
	log.Printf("auth: %s codes for user %s locked until %s after %d wrong codes (request_id=%s)",
		purpose, userID, lock.Until.UTC().Format(time.RFC3339), otpFailureBudget, requestIDFromContext(r.Context()))

	ctx := r.Context()
	actor := userID
	u, uerr := a.Repo.UserByID(ctx, userID)
	if uerr == nil && u.Username != "" {
		actor = u.Username
	}
	payload := auditPayload(map[string]any{
		"user_id": userID, "purpose": purpose, "until": lock.Until.UTC(), "failures": otpFailureBudget,
	})
	a.auditEntry(r, AuditEntry{Actor: actor, ActorUserID: userID, Action: "auth.otp.locked", Payload: payload})

	door, notify := otpDoorName[purpose]
	if !notify || uerr != nil || u.Email == "" {
		return
	}
	sender, ok := a.mailer(r.Context()).(noticeSender)
	if !ok {
		log.Printf("auth: no notice mailer; user %s was not told their %s is locked", userID, purpose)
		return
	}
	if ok, _ := a.mailGate().take(mailGateKey); !ok {
		metrics.MailTotal.WithLabelValues("notice", "throttled").Inc()
		log.Printf("auth: mail budget spent; user %s was not told their %s is locked", userID, purpose)
		return
	}
	subject, body := otpLockNotice(door, otpLockScope(deviceID), lock.Until)
	if err := sender.SendNotice(ctx, u.Email, subject, body); err != nil {
		metrics.MailTotal.WithLabelValues("notice", "failed").Inc()
		log.Printf("auth: otp lock notice to user %s failed: %v", userID, err)
		return
	}
	metrics.MailTotal.WithLabelValues("notice", "sent").Inc()
}

// otpLockScope names the browsers a lock covers, in Chinese and English.
func otpLockScope(deviceID string) [2]string {
	if deviceID != "" {
		return [2]string{"输入这些验证码的浏览器", "the browser that entered them"}
	}
	return [2]string{"没有登录过这个账户的浏览器", "browsers that have not signed in to this account before"}
}

func otpLockNotice(door, scope [2]string, until time.Time) (subject, body string) {
	at := until.UTC().Format("2006-01-02 15:04 MST")
	subject = "Felis " + door[0] + "已暂停 · " + door[1] + " paused"
	body = fmt.Sprintf(`Felis 在 24 小时内收到了 %[1]d 次错误的邮箱验证码，已在%[5]s上暂停%[2]s，%[3]s 自动恢复。
如果不是你本人在尝试，说明有人在猜你的验证码。账户仍然安全：暂停期间，任何验证码在那里都无法登录。
你仍然可以用已绑定的 Passkey 登录，或使用其他登录过这个账户的浏览器。

Felis received %[1]d wrong email codes for this account within 24 hours and paused %[4]s on %[6]s until %[3]s.
If this wasn't you, someone is guessing your code. Your account is safe: no code works there while it is paused.
You can still sign in with a passkey you have registered, or from another browser that has signed in to this account.
`, otpFailureBudget, door[0], at, door[1], scope[0], scope[1])
	return subject, body
}
