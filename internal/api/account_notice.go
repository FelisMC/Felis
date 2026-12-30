package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/metrics"
)

// Account-change notices are best effort after the change; email-change notices go to the previous verified address.

const (
	passkeyNoticeCooldown       = 5 * time.Minute
	factorLockoutNoticeCooldown = time.Hour
)

// lockoutFactor names the sign-in factor whose failures triggered a lockout notice.
type lockoutFactor string

const (
	lockoutTOTP     lockoutFactor = "totp"
	lockoutPassword lockoutFactor = "password"
)

func (a *API) notifyFactorLockout(r *http.Request, u *StaffUser, factor lockoutFactor) {
	if u == nil || !u.EmailVerified || u.Email == "" {
		return
	}
	if _, ok := a.otpLimiter().reserve("notice:factor-lockout:"+string(factor)+":"+u.ID, factorLockoutNoticeCooldown); !ok {
		return
	}
	zhLabel, enLabel := "动态口令（TOTP）", "authenticator code (TOTP)"
	if factor == lockoutPassword {
		zhLabel, enLabel = "Owner 应急密码", "Owner emergency password"
	}
	subject, body := accountChangeNotice(
		"登录验证多次失败触发保护", "sign-in protection triggered",
		"你的 Felis 账户在 "+zhLabel+" 登录验证上短时间内失败次数过多，已触发临时保护。",
		"Too many failed "+enLabel+" sign-in attempts were made on your Felis account, triggering a temporary rate limit.",
		"检查并撤销未知的登录设备、重置相关认证凭据",
		"review your sessions, revoke unfamiliar devices, and update your sign-in factors",
		a.now(), a.noticeIP(r))
	a.notifyAccountChange(r, u.Email, subject, body)
}

// notifyAccountChange sends in the background, so that a client that hangs up cannot suppress the notice.
func (a *API) notifyAccountChange(r *http.Request, to, subject, body string) {
	if to == "" {
		return
	}
	reqID := requestIDFromContext(r.Context())
	sender, ok := a.mailer(context.WithoutCancel(r.Context())).(noticeSender)
	if !ok {
		log.Printf("auth: no notice mailer; account notice %q was not sent (request_id=%s)", subject, reqID)
		return
	}
	if ok, _ := a.takeMail(mailAccountNotice); !ok {
		metrics.MailTotal.WithLabelValues("notice", "throttled").Inc()
		log.Printf("auth: mail budget spent; account notice %q was not sent (request_id=%s)", subject, reqID)
		return
	}
	if !a.dispatchAsyncMail(func(ctx context.Context) { sendNotice(ctx, sender, to, subject, body, reqID) }) {
		metrics.MailTotal.WithLabelValues("notice", "limited").Inc()
		log.Printf("auth: mail queue full; account notice %q was not sent (request_id=%s)", subject, reqID)
	}
}

func sendNotice(ctx context.Context, sender noticeSender, to, subject, body, reqID string) {
	if err := sender.SendNotice(ctx, to, subject, body); err != nil {
		metrics.MailTotal.WithLabelValues("notice", "failed").Inc()
		log.Printf("auth: account notice failed (request_id=%s): %v", reqID, err)
		return
	}
	metrics.MailTotal.WithLabelValues("notice", "sent").Inc()
}

func (a *API) allowPasskeyNotice(r *http.Request, p *Principal) bool {
	if verifiedEmail(p) == "" {
		return false
	}
	if _, ok := a.otpLimiter().reserve("notice:passkey:"+p.UserID, passkeyNoticeCooldown); !ok {
		metrics.MailTotal.WithLabelValues("notice", "limited").Inc()
		log.Printf("auth: passkey notice throttled for user %s (request_id=%s)", p.UserID, requestIDFromContext(r.Context()))
		return false
	}
	return true
}

func verifiedEmail(p *Principal) string {
	if !p.EmailVerified {
		return ""
	}
	return p.Email
}

func (a *API) notifyPasskeyAdded(r *http.Request, p *Principal) {
	if !a.allowPasskeyNotice(r, p) {
		return
	}
	subject, body := accountChangeNotice(
		"已添加 Passkey", "passkey added",
		"你的 Felis 账户刚刚添加了一个 Passkey。", "A passkey was just added to your Felis account.",
		"删除这个 Passkey", "remove that passkey",
		a.now(), a.noticeIP(r))
	a.notifyAccountChange(r, verifiedEmail(p), subject, body)
}

func (a *API) notifyKeyAdded(r *http.Request, p *Principal, t *APIToken) {
	what, whatEN := "API 密钥", "API key"
	if t.App != "" {
		what, whatEN = "应用授权", "app authorization"
	}
	subject, body := accountChangeNotice(
		"已添加"+what, whatEN+" added",
		"你的 Felis 账户刚刚添加了一项"+what+"："+t.Name+"。", "Your Felis account just gained an "+whatEN+": "+t.Name+".",
		"撤销这项"+what, "revoke that "+whatEN,
		a.now(), a.noticeIP(r))
	a.notifyAccountChange(r, verifiedEmail(p), subject, body)
}

func (a *API) notifyStaffEmailSignIn(r *http.Request, to string) {
	subject, body := accountChangeNotice(
		"管理员账户通过邮件验证码登录", "staff sign-in with an email code",
		"你的 Felis 管理员账户刚刚通过邮件验证码登录。", "Your Felis staff account just signed in with an email code.",
		"添加 Passkey", "add a passkey",
		a.now(), a.noticeIP(r))
	a.notifyAccountChange(r, to, subject, body)
}

func (a *API) notifyPasskeyRemoved(r *http.Request, p *Principal) {
	if !a.allowPasskeyNotice(r, p) {
		return
	}
	subject, body := accountChangeNotice(
		"已删除 Passkey", "passkey removed",
		"你的 Felis 账户刚刚删除了一个 Passkey，其它设备上的登录已全部退出，全部 API 密钥也已失效。",
		"A passkey was just removed from your Felis account, every other device was signed out, and all API keys were revoked.",
		"检查剩下的 Passkey", "check the passkeys that remain",
		a.now(), a.noticeIP(r))
	a.notifyAccountChange(r, verifiedEmail(p), subject, body)
}

// notifyEmailChanged masks the new address from readers of the previous mailbox.
func (a *API) notifyEmailChanged(r *http.Request, oldEmail, newEmail string) {
	masked := maskEmail(newEmail)
	subject, body := accountChangeNotice(
		"邮箱已更换", "email changed",
		"你的 Felis 账户的邮箱刚刚更换为 "+masked+"，这个地址以后不会再收到登录验证码。",
		"The email on your Felis account was just changed to "+masked+". This address will no longer receive sign-in codes.",
		"把邮箱改回来", "change the email back",
		a.now(), a.noticeIP(r))
	a.notifyAccountChange(r, oldEmail, subject, body)
}

func (a *API) noticeIP(r *http.Request) string {
	if ip := a.clientIP(r); ip.IsValid() {
		return ip.String()
	}
	return ""
}

// notifyMigrateCodeIssued explains that restarting migration invalidates an unredeemed code.
func (a *API) notifyMigrateCodeIssued(r *http.Request, to, target string, expires time.Time) {
	exp := expires.UTC().Format("2006-01-02 15:04 MST")
	subject, body := renderNotice(
		"已签发转移码", "transfer code issued",
		"你的 Felis 账户刚刚签发了转移码。账户「"+target+"」在 "+exp+" 前使用后，你名下的全部服务器会转给它，本账户随即停用。",
		"A transfer code was just issued on your Felis account. If the account \""+target+"\" redeems it before "+exp+", every server you own moves to it and this account is retired.",
		"请立即在游戏里重新执行 /felis migrate 让这个转移码作废，再登录 Felis 在账户页退出其它设备，然后联系服务器管理员。",
		"run /felis migrate in game right away to void this code, sign in to Felis and sign out other devices on the Account page, then contact the server operator.",
		a.now(), a.noticeIP(r))
	a.notifyAccountChange(r, to, subject, body)
}

func (a *API) notifyMigrateRedeemed(r *http.Request, redeemed *RedeemedMigration, targetName string) {
	zhWhat := "你的 Felis 账户刚刚迁移给了账户「" + targetName + "」，本账户已停用，所有登录已退出。"
	enWhat := "Your Felis account was just migrated to the account \"" + targetName + "\". This account is retired and every device was signed out."
	if n := len(redeemed.Servers); n > 0 {
		list := "\n· " + strings.Join(redeemed.Servers, "\n· ")
		zhWhat += fmt.Sprintf("转过去的 %d 台服务器：%s", n, list)
		enWhat += fmt.Sprintf(" The %d servers that moved:%s", n, list)
	}
	subject, body := renderNotice("服务器已迁出", "servers migrated away", zhWhat, enWhat,
		"请立即联系服务器管理员。", "contact the server operator right away.",
		a.now(), a.noticeIP(r))
	a.notifyAccountChange(r, redeemed.SourceEmail, subject, body)
}

func accountChangeNotice(zhTitle, enTitle, zhWhat, enWhat, zhUndo, enUndo string, at time.Time, ip string) (subject, body string) {
	return renderNotice(zhTitle, enTitle, zhWhat, enWhat,
		"请立即登录 Felis，在账户页"+zhUndo+"，并退出其它设备，然后联系服务器管理员。",
		"sign in to Felis now, "+enUndo+" and sign out other devices on the Account page, then contact the server operator.",
		at, ip)
}

func renderNotice(zhTitle, enTitle, zhWhat, enWhat, zhIfNot, enIfNot string, at time.Time, ip string) (subject, body string) {
	when := at.UTC().Format("2006-01-02 15:04 MST")
	zhIP, enIP := ip, ip
	if ip == "" {
		zhIP, enIP = "未知", "unknown"
	}
	subject = "Felis " + zhTitle + " · " + enTitle
	body = fmt.Sprintf(`%s
时间：%s
来源 IP：%s
如果不是你本人操作，%s

%s
Time: %s
From IP: %s
If this wasn't you, %s
`, zhWhat, when, zhIP, zhIfNot, enWhat, when, enIP, enIfNot)
	return subject, body
}

func maskEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 {
		return "***"
	}
	first := []rune(email[:at])[0]
	return string(first) + "***" + email[at:]
}
