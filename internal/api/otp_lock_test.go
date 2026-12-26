package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type noticeMailer struct {
	captureMailer
	noticeMu sync.Mutex
	notices  []string // "to|subject|body"
}

func (m *noticeMailer) SendNotice(_ context.Context, email, subject, body string) error {
	m.noticeMu.Lock()
	m.notices = append(m.notices, email+"|"+subject+"|"+body)
	m.noticeMu.Unlock()
	return nil
}

func TestLoginDoorLocksAfterDailyWrongCodeBudget(t *testing.T) {
	api, repo, _ := seedLoginEmailAPI(t)
	mailer := &noticeMailer{}
	api.Mailer = mailer
	clock := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { return clock }
	eh := api.ExternalHandler()

	start := func() {
		t.Helper()
		clock = clock.Add(otpResendCooldown + time.Second)
		if w := do(eh, "POST", "/api/v1/auth/email/start", `{"email":"player@example.net"}`, jsonHeader); w.Code != http.StatusAccepted {
			t.Fatalf("start = %d (%s)", w.Code, w.Body.String())
		}
		api.WaitAsyncMail()
	}
	verify := func(code string) int {
		t.Helper()
		w := do(eh, "POST", "/api/v1/auth/email/verify", `{"email":"player@example.net","code":"`+code+`"}`, jsonHeader)
		if w.Code != http.StatusOK {
			if c := decodeErr(t, w); c != "invalid_code" {
				t.Fatalf("verify answered %d %s; the login door must only ever say invalid_code", w.Code, c)
			}
		}
		return w.Code
	}

	for i := 0; i < otpFailureBudget; i++ {
		if i%4 == 0 {
			start()
		}
		if code := verify("not-the-code"); code != http.StatusBadRequest {
			t.Fatalf("wrong guess %d = %d", i+1, code)
		}
	}
	api.WaitAsyncMail()
	sends := mailer.calls
	liveCode := mailer.code

	if len(mailer.notices) != 1 || !strings.HasPrefix(mailer.notices[0], "Player@Example.NET|") {
		t.Fatalf("lock notices = %q, want one to the stored address", mailer.notices)
	}
	var lockAudits int
	for _, a := range repo.audits {
		if a.Action == "auth.otp.locked" {
			lockAudits++
			if a.Actor != "player" || !strings.Contains(string(a.Payload), `"purpose":"login_email"`) {
				t.Fatalf("lock audit = %+v", a)
			}
		}
	}
	if lockAudits != 1 {
		t.Fatalf("lock audits = %d, want 1", lockAudits)
	}

	// Locked: the right code fails like a wrong one, and a resend mails nothing.
	if code := verify(liveCode); code != http.StatusBadRequest {
		t.Fatalf("right code while locked = %d, want 400", code)
	}
	start()
	api.WaitAsyncMail()
	if mailer.calls != sends {
		t.Fatalf("a locked door mailed a code (%d sends, want %d)", mailer.calls, sends)
	}
	if len(mailer.notices) != 1 {
		t.Fatalf("a standing lock re-sent the notice: %d", len(mailer.notices))
	}

	// The window ends: a fresh send and its code work again.
	clock = clock.Add(otpFailureWindow)
	start()
	if mailer.calls != sends+1 {
		t.Fatalf("no code mailed after the window (%d sends)", mailer.calls)
	}
	if code := verify(mailer.code); code != http.StatusOK {
		t.Fatalf("right code after the window = %d, want 200", code)
	}
}

func TestStrangersCannotLockAKnownBrowserOutOfEmailSignIn(t *testing.T) {
	api, _, mailer := seedLoginEmailAPI(t)
	clock := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { return clock }
	eh := api.ExternalHandler()
	send := func(path, body, cookie string) *httptest.ResponseRecorder {
		t.Helper()
		w := do(eh, "POST", path, body, map[string]string{"Content-Type": "application/json", "Cookie": cookie})
		api.WaitAsyncMail()
		return w
	}
	start := func(cookie string) {
		t.Helper()
		clock = clock.Add(otpResendCooldown + time.Second)
		if w := send("/api/v1/auth/email/start", `{"email":"player@example.net"}`, cookie); w.Code != http.StatusAccepted {
			t.Fatalf("start = %d (%s)", w.Code, w.Body.String())
		}
	}
	verify := func(code, cookie string) *httptest.ResponseRecorder {
		t.Helper()
		return send("/api/v1/auth/email/verify", `{"email":"player@example.net","code":"`+code+`"}`, cookie)
	}

	start("")
	first := verify(mailer.code, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first sign-in = %d (%s)", first.Code, first.Body.String())
	}
	var known string
	for _, c := range first.Result().Cookies() {
		if c.Name == deviceCookieName {
			known = c.Name + "=" + c.Value
		}
	}
	if known == "" {
		t.Fatal("signing in left the browser no device cookie")
	}

	for i := range otpFailureBudget {
		if i%4 == 0 {
			start("")
		}
		verify("not-the-code", "")
	}
	start(known)
	if w := verify(mailer.code, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("right code from a new browser while locked = %d, want 400", w.Code)
	}
	if w := verify(mailer.code, known); w.Code != http.StatusOK {
		t.Fatalf("right code from the known browser = %d (%s), want 200", w.Code, w.Body.String())
	}

	start(known)
	for range otpFailureBudget {
		verify("not-the-code", known)
	}
	if w := verify(mailer.code, known); w.Code != http.StatusBadRequest {
		t.Fatalf("right code after the known browser spent its own budget = %d, want 400", w.Code)
	}
}

func TestOnboardDoorLockAnswers429(t *testing.T) {
	repo := newFakeRepo()
	repo.staff["player"] = &StaffUser{ID: "u1", Username: "player", Email: "old@example.net"}
	mailer := &noticeMailer{}
	api := newTestAPI(repo, newFakeCluster())
	api.External = staticExternal{p: &Principal{UserID: "u1", Email: "u1@example.net", Role: "user"}}
	api.Mailer = mailer
	clock := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { return clock }
	eh := api.ExternalHandler()

	var last int
	for i := 0; i < otpFailureBudget; i++ {
		if i%4 == 0 {
			clock = clock.Add(otpResendCooldown + time.Second)
			if w := do(eh, "POST", "/api/v1/account/email/start", `{"email":"player@example.net"}`, nil); w.Code != http.StatusAccepted {
				t.Fatalf("start = %d (%s)", w.Code, w.Body.String())
			}
		}
		w := do(eh, "POST", "/api/v1/account/email/verify", `{"code":"not-the-code"}`, nil)
		last = w.Code
		if i == otpFailureBudget-1 {
			if c := decodeErr(t, w); w.Code != http.StatusTooManyRequests || c != "otp_account_locked" {
				t.Fatalf("10th wrong code = %d %s, want 429 otp_account_locked", w.Code, c)
			}
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("locked answer carries no Retry-After")
			}
		}
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("last = %d", last)
	}
	if len(mailer.notices) != 0 {
		t.Fatalf("onboarding lock mailed a notice: %q", mailer.notices)
	}
	clock = clock.Add(otpResendCooldown + time.Second)
	sends := mailer.calls
	w := do(eh, "POST", "/api/v1/account/email/start", `{"email":"player@example.net"}`, nil)
	if c := decodeErr(t, w); w.Code != http.StatusTooManyRequests || c != "otp_account_locked" || mailer.calls != sends {
		t.Fatalf("start while locked = %d %s (sends %d→%d), want 429 and no mail", w.Code, c, sends, mailer.calls)
	}
}
