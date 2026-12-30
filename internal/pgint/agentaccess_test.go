//go:build pgint

package pgint

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/store"
)

const (
	agentHost   = "console.pgint.example"
	appRedirect = "https://app.example.net/callback"
	appVerifier = "a-verifier-that-only-the-application-knows-0001"
)

func hexSum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// agentRig is the API on the real database, with a clock that a test moves.
type agentRig struct {
	h      http.Handler
	user   *api.UserView
	cookie string
	mu     sync.Mutex
	at     time.Time
}

func (g *agentRig) now() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.at
}

func (g *agentRig) wait(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.at = g.at.Add(d)
}

func newAgentRig(t *testing.T) *agentRig {
	t.Helper()
	ctx := context.Background()
	for _, key := range []string{api.LocalAuthEnabledKey, api.APITokensEnabledKey} {
		if err := repo.SetSetting(ctx, key, []byte("true")); err != nil {
			t.Fatal(err)
		}
	}
	g := &agentRig{user: newUser(t, "user", "agent"), cookie: "cookie-" + suffix(t), at: mustNow()}
	mustExec(t, `UPDATE users SET email = $2, email_verified = true WHERE id = $1`, g.user.ID, g.user.ID+"@example.net")
	if err := repo.CreateSession(ctx, api.NewSession{
		TokenHash: hexSum(g.cookie), UserID: g.user.ID, CreatedAt: g.at, ExpiresAt: g.at.Add(30 * 24 * time.Hour), ClientIP: "192.0.2.1",
	}); err != nil {
		t.Fatal(err)
	}
	g.h = (&api.API{
		Repo: repo, FactorSecretKey: bytes.Repeat([]byte{7}, 32), Now: g.now, DefaultMode: api.ModeCommunity,
		External: api.SessionAuth{Repo: repo, RootDomain: "pgint.example", Now: g.now},
	}).ExternalHandler()
	return g
}

func (g *agentRig) send(method, path, contentType, body string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://"+agentHost+path, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	g.h.ServeHTTP(w, r)
	return w
}

func (g *agentRig) register(t *testing.T, name string) string {
	t.Helper()
	w := g.send("POST", "/api/v1/oauth/register", "application/json", `{"client_name":"`+name+`","redirect_uris":["`+appRedirect+`"]}`)
	var answer struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", w.Code, w.Body.String())
	}
	return answer.ClientID
}

// authorize is the click of the signed-in person; it returns the code that their browser takes to the application.
func (g *agentRig) authorize(t *testing.T, client string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"request": map[string]string{
			"response_type": "code", "client_id": client, "redirect_uri": appRedirect,
			"code_challenge": challengeOf(appVerifier), "code_challenge_method": "S256", "state": "s1",
		},
		"scope": "read", "expires_at": g.now().Add(90 * 24 * time.Hour),
	})
	w := g.send("POST", "/api/v1/oauth/authorize", "application/json", string(body), "Cookie", "__Host-felis_session="+g.cookie)
	var answer struct {
		RedirectTo string `json:"redirect_to"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || w.Code != http.StatusOK {
		t.Fatalf("authorize = %d %s", w.Code, w.Body.String())
	}
	u, err := url.Parse(answer.RedirectTo)
	if err != nil || !strings.HasPrefix(answer.RedirectTo, appRedirect+"?") || u.Query().Get("state") != "s1" {
		t.Fatalf("authorize leads to %q", answer.RedirectTo)
	}
	return u.Query().Get("code")
}

type tokenPair struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Error   string `json:"error"`
}

func (g *agentRig) token(form url.Values) (int, tokenPair) {
	w := g.send("POST", "/api/v1/oauth/token", "application/x-www-form-urlencoded", form.Encode())
	var p tokenPair
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	return w.Code, p
}

func redemption(client, code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code},
		"redirect_uri": {appRedirect}, "code_verifier": {appVerifier}}
}

func refreshing(client, token string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {token}}
}

func (g *agentRig) signIn(t *testing.T) (client, code string, p tokenPair) {
	t.Helper()
	client = g.register(t, "Agent")
	code = g.authorize(t, client)
	status, p := g.token(redemption(client, code))
	if status != http.StatusOK || p.Access == "" || p.Refresh == "" {
		t.Fatalf("token = %d %+v", status, p)
	}
	return client, code, p
}

// opensMCP is whether the access token calls a tool that names its owner.
func (g *agentRig) opensMCP(access string) bool {
	w := g.send("POST", "/mcp", "application/json",
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_account","arguments":{}}}`,
		"Authorization", "Bearer "+access, "Accept", "application/json, text/event-stream")
	return w.Code == http.StatusOK && strings.Contains(w.Body.String(), g.user.Username)
}

func TestAnApplicationReachesOnlyMCP(t *testing.T) {
	g := newAgentRig(t)
	_, _, p := g.signIn(t)
	if !g.opensMCP(p.Access) {
		t.Fatal("the access token does not open /mcp")
	}
	for _, token := range []string{p.Access, p.Refresh} {
		if w := g.send("GET", "/api/v1/me", "", "", "Authorization", "Bearer "+token); w.Code != http.StatusUnauthorized {
			t.Errorf("%.10s… at the API = %d, want 401", token, w.Code)
		}
	}
	if g.opensMCP(p.Refresh) {
		t.Error("a refresh token opens /mcp")
	}
	g.wait(2 * time.Hour)
	if g.opensMCP(p.Access) {
		t.Error("the access token outlives its hour")
	}
}

func TestACodeServesOnlyTheApplicationItWasMadeFor(t *testing.T) {
	g := newAgentRig(t)
	client, other := g.register(t, "Agent"), g.register(t, "Other")
	code := g.authorize(t, client)
	for name, change := range map[string][2]string{
		"another verifier":    {"code_verifier", "a-verifier-that-somebody-guessed-000000000001"},
		"no verifier":         {"code_verifier", ""},
		"another application": {"client_id", other},
		"another address":     {"redirect_uri", "https://evil.example.net/callback"},
	} {
		form := redemption(client, code)
		form.Set(change[0], change[1])
		if status, p := g.token(form); status != http.StatusBadRequest || p.Error != "invalid_grant" {
			t.Errorf("a code with %s = %d %+v, want 400 invalid_grant", name, status, p)
		}
	}
	g.wait(6 * time.Minute)
	if status, p := g.token(redemption(client, code)); status != http.StatusBadRequest || p.Error != "invalid_grant" {
		t.Errorf("a code after its five minutes = %d %+v, want 400 invalid_grant", status, p)
	}
}

func TestASpentCodeOrTokenEndsTheSignIn(t *testing.T) {
	for name, replay := range map[string]func(g *agentRig, client, code string, first tokenPair) url.Values{
		"code": func(_ *agentRig, client, code string, _ tokenPair) url.Values { return redemption(client, code) },
		"refresh token": func(_ *agentRig, client, _ string, first tokenPair) url.Values {
			return refreshing(client, first.Refresh)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newAgentRig(t)
			client, code, first := g.signIn(t)
			status, second := g.token(refreshing(client, first.Refresh))
			if status != http.StatusOK || !g.opensMCP(second.Access) {
				t.Fatalf("refresh = %d %+v", status, second)
			}
			if g.opensMCP(first.Access) {
				t.Error("the access token still works after it was replaced")
			}
			g.wait(2 * time.Minute)
			if status, p := g.token(replay(g, client, code, first)); status != http.StatusBadRequest || p.Error != "invalid_grant" {
				t.Errorf("replay = %d %+v, want 400 invalid_grant", status, p)
			}
			if g.opensMCP(second.Access) {
				t.Error("the access token works after the replay")
			}
			if status, p := g.token(refreshing(client, second.Refresh)); status != http.StatusBadRequest {
				t.Errorf("the newest refresh token after the replay = %d %+v, want 400", status, p)
			}
		})
	}
}

func TestARefreshWhoseAnswerWasLostCanBeRepeated(t *testing.T) {
	g := newAgentRig(t)
	client, _, first := g.signIn(t)
	_, second := g.token(refreshing(client, first.Refresh))
	g.wait(20 * time.Second)
	status, again := g.token(refreshing(client, first.Refresh))
	if status != http.StatusOK || again != second || !g.opensMCP(again.Access) {
		t.Fatalf("the repeated refresh = %d %+v, want the pair %+v", status, again, second)
	}
	if status, p := g.token(refreshing(g.register(t, "Other"), first.Refresh)); status != http.StatusBadRequest || g.opensMCP(second.Access) {
		t.Fatalf("another application repeats the refresh = %d %+v; want 400 and the sign-in ended", status, p)
	}
}

// pileUp holds a row until n calls wait for it, so that each has read what it could before any goes on.
func pileUp(t *testing.T, n int, call func(i int), row, id string) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(row+" FOR UPDATE", id); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { call(i) })
	}
	waitForLockWaiters(t, "", n)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

func TestACodeIsRedeemedOnceUnderConcurrency(t *testing.T) {
	g := newAgentRig(t)
	client := g.register(t, "Agent")
	code := g.authorize(t, client)
	pairs := make([]tokenPair, 8)
	pileUp(t, len(pairs), func(i int) { _, pairs[i] = g.token(redemption(client, code)) },
		`SELECT 1 FROM oauth_grants WHERE token_id = (SELECT id FROM api_tokens WHERE user_id = $1)`, g.user.ID)
	issued := 0
	for _, p := range pairs {
		if p.Access == "" {
			continue
		}
		issued++
		if g.opensMCP(p.Access) {
			t.Error("an access token works although its code was presented again")
		}
	}
	if issued != 1 {
		t.Fatalf("%d of 8 redemptions gave tokens, want 1", issued)
	}
}

func TestRemovingAnApplicationEndsItsAccess(t *testing.T) {
	g := newAgentRig(t)
	client, _, p := g.signIn(t)
	keys, err := repo.ListAPITokens(context.Background(), g.user.ID, g.now())
	if err != nil || len(keys) != 1 || keys[0].App != "app.example.net" {
		t.Fatalf("ListAPITokens = %+v, %v, want the application", keys, err)
	}
	w := g.send("DELETE", "/api/v1/account/api-tokens/"+keys[0].ID, "", "", "Cookie", "__Host-felis_session="+g.cookie)
	if w.Code != http.StatusOK && w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", w.Code, w.Body.String())
	}
	if g.opensMCP(p.Access) {
		t.Error("the access token works after the application was removed")
	}
	if status, answer := g.token(refreshing(client, p.Refresh)); status != http.StatusBadRequest {
		t.Errorf("refresh after the application was removed = %d %+v, want 400", status, answer)
	}
}

func newApproval(t *testing.T, key *api.APIToken, path string) *api.Approval {
	t.Helper()
	now := mustNow()
	q := &api.Approval{ID: "ap-" + suffix(t), UserID: key.UserID, Key: api.APIToken{ID: key.ID}, Method: "POST", Route: "/api/v1/users", Path: path,
		RequestHash: hexSum(path), BodySealed: []byte("sealed"), CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if _, err := repo.CreateApproval(context.Background(), q, 10, now); err != nil {
		t.Fatalf("CreateApproval: %v", err)
	}
	return q
}

func TestARequestIsDecidedOnceUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "owner", "decide")
	key, _ := newKey(t, u.ID, "decide", nil)
	q := newApproval(t, key, "/api/v1/users")
	errs := make([]error, 8)
	pileUp(t, len(errs), func(i int) {
		to := []api.ApprovalStatus{api.ApprovalRunning, api.ApprovalDenied}[i%2]
		_, errs[i] = repo.DecideApproval(ctx, u.ID, q.ID, to, mustNow())
	}, `SELECT 1 FROM approval_requests WHERE id = $1`, q.ID)
	decided := 0
	for _, err := range errs {
		switch {
		case err == nil:
			decided++
		case !errors.Is(err, api.ErrConflict):
			t.Errorf("DecideApproval: %v", err)
		}
	}
	if decided != 1 {
		t.Fatalf("%d decisions went through, want 1", decided)
	}
	if rowExists(t, `SELECT 1 FROM approval_requests WHERE id = $1 AND body_sealed IS NOT NULL`, q.ID) {
		t.Error("the request body is kept after the decision")
	}
}

func TestNoRequestOutlivesItsKey(t *testing.T) {
	ctx := context.Background()
	u, stranger := newUser(t, "owner", "outlive"), newUser(t, "owner", "outlive-other")
	key, _ := newKey(t, u.ID, "outlive", nil)
	q := newApproval(t, key, "/api/v1/users")
	if _, err := repo.DecideApproval(ctx, stranger.ID, q.ID, api.ApprovalRunning, mustNow()); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("approval by another account = %v, want ErrNotFound", err)
	}
	if err := repo.RevokeAPIToken(ctx, u.ID, key.ID, mustNow()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DecideApproval(ctx, u.ID, q.ID, api.ApprovalRunning, mustNow()); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("approval after the key was revoked = %v, want ErrConflict", err)
	}
	late := *q
	late.ID, late.RequestHash = "ap-"+suffix(t), hexSum("late")
	if _, err := repo.CreateApproval(ctx, &late, 10, mustNow()); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("a request of a revoked key = %v, want ErrNotFound", err)
	}
}

func TestPendingRequestsStayWithinTheLimitUnderConcurrency(t *testing.T) {
	u := newUser(t, "owner", "pending")
	key, _ := newKey(t, u.ID, "pending", nil)
	now := mustNow()
	errs := make([]error, 8)
	pileUp(t, len(errs), func(i int) {
		id := fmt.Sprintf("ap-%s-%d", key.ID, i)
		_, errs[i] = repo.CreateApproval(context.Background(), &api.Approval{ID: id, UserID: u.ID, Key: api.APIToken{ID: key.ID},
			Method: "POST", Route: "/r", Path: "/r", RequestHash: hexSum(id), CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, 3, now)
	}, `SELECT 1 FROM api_tokens WHERE id = $1`, key.ID)
	kept := 0
	for _, err := range errs {
		switch {
		case err == nil:
			kept++
		case !errors.Is(err, api.ErrApprovalLimit):
			t.Errorf("CreateApproval: %v", err)
		}
	}
	if kept != 3 {
		t.Fatalf("%d requests wait under a limit of 3", kept)
	}
}

func TestUpgradeKeepsWhatExistingKeysMayDo(t *testing.T) {
	const agentAccess = 72
	ctx := context.Background()
	drv, ms := emptySchema(t)
	at := slices.IndexFunc(ms, func(m store.Migration) bool { return m.Version == agentAccess })
	if _, err := store.Up(ctx, drv, ms[:at]); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`INSERT INTO users (id, username, role) VALUES ('u1', 'steve', 'user')`,
		`INSERT INTO api_tokens (id, user_id, name, prefix, token_hash) VALUES ('old', 'u1', 'ci', 'felis_pat_old', 'h-old')`,
	} {
		if _, err := drv.DB().Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Up(ctx, drv, ms); err != nil {
		t.Fatal(err)
	}
	if _, key, err := api.NewPGRepo(drv.DB()).APITokenUser(ctx, "h-old", mustNow()); err != nil || key.Scope != api.KeyFull {
		t.Fatalf("a key made before the upgrade = %+v, %v, want full access", key, err)
	}
	if _, err := drv.DB().Exec(`INSERT INTO api_tokens (id, user_id, name, prefix, token_hash) VALUES ('new', 'u1', 'ci', 'felis_pat_new', 'h-new')`); err != nil {
		t.Fatal(err)
	}
	if _, key, err := api.NewPGRepo(drv.DB()).APITokenUser(ctx, "h-new", mustNow()); err != nil || key.Scope != api.KeyRead {
		t.Fatalf("a key stored without a scope = %+v, %v, want read access", key, err)
	}
}
