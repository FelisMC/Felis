package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var patternName = regexp.MustCompile(`\{[^}]+\}`)

// The contract is the source of what each route has to do with each key.
func TestEveryRouteHoldsKeysToTheContract(t *testing.T) {
	documented := oasDocumentedFacets(t)
	a := newTestAPI(newFakeRepo(), newFakeCluster())
	ran := false
	routes := a.externalAPIRoutes()
	for i := range routes {
		routes[i].h = func(http.ResponseWriter, *http.Request) { ran = true }
	}
	owner := func(scope KeyScope) http.Handler {
		return a.buildFace(faceExternal, routes, func(h http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				p := &Principal{UserID: "o1", Role: "owner", ViaAdminAccess: true, EmailVerified: true, APIKey: "felis_pat_x", KeyID: "k-" + string(scope), KeyScope: scope}
				h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal, p)))
			})
		})
	}
	refusal := map[string][3]string{
		"read":     {"", "", ""},
		"operate":  {"key_scope", "", ""},
		"full":     {"key_scope", "key_scope", ""},
		"approval": {"key_scope", "key_scope", "approval_required"},
		"session":  {"session_required", "session_required", "session_required"},
	}
	checked := 0
	for i, scope := range []KeyScope{"read", "operate", "full"} {
		h := owner(scope)
		for _, rt := range routes {
			route := rt.Method + " " + rt.Pattern
			if rt.Public {
				continue
			}
			want, known := refusal[documented[route].key]
			if !known {
				if documented[route].key != "partly-approval" {
					t.Fatalf("%s has the undocumented key rule %q", route, documented[route].key)
				}
				continue
			}
			checked++
			a.Repo.(*fakeRepo).approvals = nil
			ran = false
			w := do(h, rt.Method, "https://op.console."+testRoot+patternName.ReplaceAllString(rt.Pattern, "x"), "", nil)
			got := ""
			if !ran {
				got = decodeErr(t, w)
			}
			if got != want[i] {
				t.Errorf("%s with a %s key: refused with %q, want %q", route, scope, got, want[i])
			}
		}
	}
	if checked < 600 {
		t.Fatalf("only %d route and key pairs were checked", checked)
	}
}

func TestUnknownKeyScopeOpensNothing(t *testing.T) {
	for _, scope := range []KeyScope{"", "admin", "FULL"} {
		for _, need := range []KeyScope{"read", "operate", "full", "", "admin"} {
			if scope.covers(need) {
				t.Errorf("a key with scope %q covers %q", scope, need)
			}
		}
	}
}

type approvalFixture struct {
	*tokenFixture
	key string
	tok APIToken
	now time.Time
}

// newApprovalFixture has an owner whose full key may ask for changes, another administrator and a disabled player.
func newApprovalFixture(t *testing.T) *approvalFixture {
	t.Helper()
	f := &approvalFixture{tokenFixture: newTokenFixture(t)}
	f.now = f.api.now()
	f.api.Now = func() time.Time { return f.now }
	f.repo.passkeyCreds["owner-key"] = PasskeyCredential{ID: "owner-key", UserID: "owner1", Domain: testPasskeyDomain, UserVerified: true}
	f.repo.passkeyCreds["admin-key"] = PasskeyCredential{ID: "admin-key", UserID: "admin1", Domain: testPasskeyDomain, UserVerified: true}
	f.repo.staff["admin"] = &StaffUser{ID: "admin1", Username: "admin", Email: "admin@" + testRoot, Role: "admin", EmailVerified: true}
	f.repo.sessions[hashCookie("admin-session")] = &fakeSession{userID: "admin1", expiresAt: f.now.Add(time.Hour)}
	f.repo.sessions[hashCookie("owner-session")].expiresAt = f.now.Add(90 * 24 * time.Hour)
	locked := UserView{ID: "u9", Username: "locked", Email: "locked@example.net", Role: "user", Disabled: true}
	f.repo.seededUsers = append(f.repo.seededUsers, seededUser{view: locked, detail: UserDetail{UserView: locked}})
	f.key, f.tok = f.ownerKey(t, "full")
	return f
}

const enableLocked = "/api/v1/users/u9/disable"

// ask sends the request that lets a disabled user in again and returns the approval it waits for.
func (f *approvalFixture) ask(t *testing.T) string {
	t.Helper()
	w := f.withKey("POST", tokenOpHost, enableLocked, `{"disabled":false}`, f.key)
	var got struct {
		Approval approvalTicket `json:"approval"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusForbidden || got.Approval.ID == "" {
		t.Fatalf("a key that lets a user in = %d %s, want a request for approval", w.Code, w.Body.String())
	}
	if want := "https://" + tokenOpHost + "/account/approvals/" + got.Approval.ID; got.Approval.URL != want {
		t.Fatalf("approval address = %q, want %q", got.Approval.URL, want)
	}
	return got.Approval.ID
}

func (f *approvalFixture) stillLocked() bool {
	return slices.ContainsFunc(f.repo.seededUsers, func(u seededUser) bool { return u.view.ID == "u9" && u.view.Disabled })
}

func (f *approvalFixture) decide(id, verb, cookie string) *httptest.ResponseRecorder {
	return f.withSession("POST", tokenOpHost, "/api/v1/account/approvals/"+id+"/"+verb, "", cookie)
}

func TestOnlyTheKeysOwnerApproves(t *testing.T) {
	f := newApprovalFixture(t)
	id := f.ask(t)
	if again := f.ask(t); again != id {
		t.Errorf("the same request asked again = approval %s, want %s", again, id)
	}

	path := "/api/v1/account/approvals/" + id
	if w := f.withKey("POST", tokenOpHost, path+"/approve", "", f.key); w.Code != http.StatusForbidden || decodeErr(t, w) != "session_required" {
		t.Errorf("a key approving its own request = %d %s", w.Code, w.Body.String())
	}
	if w := f.decide(id, "approve", "admin-session"); w.Code != http.StatusNotFound {
		t.Errorf("another administrator approving = %d %s", w.Code, w.Body.String())
	}
	if w := f.withSession("GET", tokenOpHost, path, "", "admin-session"); w.Code != http.StatusNotFound {
		t.Errorf("another administrator reading = %d %s", w.Code, w.Body.String())
	}
	other, _ := f.ownerKey(t, "full")
	if w := f.withKey("GET", tokenOpHost, path, "", other); w.Code != http.StatusNotFound {
		t.Errorf("another key of the owner reading = %d %s", w.Code, w.Body.String())
	}
	if !f.stillLocked() {
		t.Fatal("the user was let in before the owner approved")
	}

	if w := f.decide(id, "approve", "owner-session"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"done"`) || f.stillLocked() {
		t.Fatalf("the owner approving = %d %s, still locked %v", w.Code, w.Body.String(), f.stillLocked())
	}
	if w := f.decide(id, "approve", "owner-session"); w.Code != http.StatusConflict || decodeErr(t, w) != "approval_decided" {
		t.Fatalf("approving twice = %d %s", w.Code, w.Body.String())
	}
}

func TestNoApprovalAfterItEnded(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, f *approvalFixture, id string){
		"denied": func(t *testing.T, f *approvalFixture, id string) {
			if w := f.decide(id, "deny", "owner-session"); w.Code != http.StatusOK {
				t.Fatalf("deny = %d %s", w.Code, w.Body.String())
			}
		},
		"a day later": func(_ *testing.T, f *approvalFixture, _ string) { f.now = f.now.Add(24 * time.Hour) },
		"key revoked": func(t *testing.T, f *approvalFixture, _ string) {
			if w := f.withSession("DELETE", tokenOpHost, "/api/v1/account/api-tokens/"+f.tok.ID, "", "owner-session"); w.Code != http.StatusNoContent {
				t.Fatalf("revoke = %d %s", w.Code, w.Body.String())
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newApprovalFixture(t)
			id := f.ask(t)
			end(t, f, id)
			if w := f.decide(id, "approve", "owner-session"); w.Code != http.StatusConflict || decodeErr(t, w) != "approval_decided" {
				t.Errorf("approve = %d %s, want 409 approval_decided", w.Code, w.Body.String())
			}
			if !f.stillLocked() {
				t.Error("the user was let in")
			}
		})
	}
}

func TestApprovedRequestRunsWithTheRightsOfThatMoment(t *testing.T) {
	f := newApprovalFixture(t)
	id := f.ask(t)
	f.repo.staff["owner"].Role = "admin"
	if w := f.decide(id, "approve", "owner-session"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"failed"`) || !f.stillLocked() {
		t.Fatalf("approving after losing the owner role = %d %s, still locked %v", w.Code, w.Body.String(), f.stillLocked())
	}
}

func TestRequestsThatReadTwoWaysAreRefused(t *testing.T) {
	f := newApprovalFixture(t)
	for _, body := range []string{
		`{"disabled":true,"disabled":false}`, `{"disabled":true,"Disabled":false}`, `{"di\u017fabled":false,"disabled":true}`, `{"disabled":true}{"disabled":false}`,
	} {
		if w := f.withKey("POST", tokenOpHost, enableLocked, body, f.key); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", body, w.Code, w.Body.String())
		}
	}
	if !f.stillLocked() || len(f.repo.approvals) != 0 {
		t.Fatalf("still locked %v, approvals %d", f.stillLocked(), len(f.repo.approvals))
	}
}

func TestApprovalShowsNoPassword(t *testing.T) {
	const password = "correct horse battery"
	f := newApprovalFixture(t)
	w := f.withKey("PUT", tokenOpHost, "/api/v1/settings/smtp",
		fmt.Sprintf(`{"host":"mail.example.net","port":587,"username":"felis","password":%q,"from":"felis@example.net"}`, password), f.key)
	if w.Code != http.StatusForbidden || decodeErr(t, w) != "approval_required" {
		t.Fatalf("mail settings with a key = %d %s", w.Code, w.Body.String())
	}
	q := f.repo.approvals[0]
	if strings.Contains(string(q.BodySealed), password) {
		t.Error("the stored request holds the password in the clear")
	}
	got := f.withSession("GET", tokenOpHost, "/api/v1/account/approvals/"+q.ID, "", "owner-session")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "mail.example.net") || strings.Contains(got.Body.String(), password) {
		t.Fatalf("approval page = %d %s, want the host and no password", got.Code, got.Body.String())
	}
}
