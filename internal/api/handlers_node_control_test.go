package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/updates"
)

type fakeNodeControl struct {
	tasks   []nodecontrol.Task
	calls   int
	err     error
	request nodecontrol.Request
	actor   string
	host    json.RawMessage
	key     string
	quiet   []time.Time
	ignores []string
	file    string
}

func (f *fakeNodeControl) List(context.Context) ([]nodecontrol.Task, error) { return f.tasks, f.err }
func (f *fakeNodeControl) Get(context.Context, string) (nodecontrol.Task, error) {
	if f.err != nil {
		return nodecontrol.Task{}, f.err
	}
	if len(f.tasks) == 0 {
		return nodecontrol.Task{}, nodecontrol.ErrNotFound
	}
	return f.tasks[0], nil
}
func (f *fakeNodeControl) Start(_ context.Context, r nodecontrol.Request, actor string) (nodecontrol.Task, error) {
	f.calls++
	f.request = r
	f.actor = actor
	return nodecontrol.Task{ID: "task", Request: r, State: "running"}, f.err
}
func (f *fakeNodeControl) Host(context.Context) (json.RawMessage, error) { return f.host, f.err }
func (f *fakeNodeControl) OffsiteKey(context.Context) (string, error) {
	if f.key == "" {
		return "", nodecontrol.ErrNotFound
	}
	return f.key, f.err
}
func (f *fakeNodeControl) Quiet(_ context.Context, until time.Time) error {
	f.quiet = append(f.quiet, until)
	return f.err
}
func (f *fakeNodeControl) Ignore(_ context.Context, key string, ignored bool) error {
	f.ignores = append(f.ignores, fmt.Sprintf("%s=%v", key, ignored))
	return f.err
}
func (f *fakeNodeControl) Artifact(_ context.Context, id string) (io.ReadCloser, int64, string, error) {
	if f.err != nil {
		return nil, 0, "", f.err
	}
	if f.file == "" {
		return nil, 0, "", nodecontrol.ErrNotFound
	}
	return io.NopCloser(strings.NewReader(f.file)), int64(len(f.file)), "felis-support-" + id + ".tar.gz", nil
}

const nodeTaskPath = "/api/v1/settings/node-control/tasks"
const nodeTaskBody = `{"action":"approve","name":"worker-01","sshTarget":"worker-01","confirmMaintenance":true}`

func TestNodeControlOwnerBoundaryAndRetries(t *testing.T) {
	for _, role := range []string{"user", "admin", "owner"} {
		a := newTestAPI(newFakeRepo(), newFakeCluster())
		a.External = staticExternal{p: &Principal{UserID: "actor", Role: role, ViaAdminAccess: role != "user"}}
		control := &fakeNodeControl{tasks: []nodecontrol.Task{{ID: "task", State: "failed", Request: nodecontrol.Request{Action: "approve", Name: "worker-01", SSHTarget: "worker-01", ConfirmMaintenance: true}}}}
		a.NodeControl = control
		for _, tc := range []struct {
			method, path, body string
			want               int
		}{{"GET", "/api/v1/settings/node-control", "", 200}, {"GET", nodeTaskPath + "/task", "", 200}, {"POST", nodeTaskPath, nodeTaskBody, 202}, {"POST", nodeTaskPath + "/task/retry", "", 202}} {
			w := do(a.ExternalHandler(), tc.method, tc.path, tc.body, jsonHeader)
			want := tc.want
			if role != "owner" {
				want = 403
			}
			if w.Code != want {
				t.Fatalf("%s %s: %d %s", role, tc.path, w.Code, w.Body.String())
			}
		}
		if role != "owner" && control.calls != 0 {
			t.Fatal("nonowner reached root operations")
		}
		if role == "owner" && (control.actor != "actor" || control.request.Name != "worker-01") {
			t.Fatal("actor/scope not preserved")
		}
	}
}

func TestOpsTokenStartsOnlyTheCommandLineTasks(t *testing.T) {
	a := newTestAPI(newFakeRepo(), newFakeCluster())
	a.Internal = callerTokensForTest()
	control := &fakeNodeControl{}
	a.NodeControl = control
	const path = "/api/v1/internal/host-tasks"
	for _, body := range []string{
		`{"action":"rotate-token","confirmMaintenance":true,"params":{"kind":"db"}}`,
		`{"action":"db-restore","confirmMaintenance":true,"params":{"bundle":"felis-db-20261212T000000Z-manual.tar"}}`,
		`{"action":"connection-configure","confirmMaintenance":true,"params":{"mode":"local"}}`,
	} {
		if w := do(a.InternalHandler(), "POST", path, body, bearer("tok-ops")); w.Code != 403 {
			t.Fatalf("%s: %d %s, want 403", body, w.Code, w.Body.String())
		}
	}
	if control.calls != 0 {
		t.Fatal("the ops token started a task outside the command line's list")
	}
	w := do(a.InternalHandler(), "POST", path, `{"action":"fence","name":"worker-01","confirmMaintenance":true}`, bearer("tok-ops"))
	if w.Code != 202 || control.actor != commandLineActor || control.request.Name != "worker-01" {
		t.Fatalf("fence: %d %s, actor %q", w.Code, w.Body.String(), control.actor)
	}
}

func TestNodeControlErrorsAndStartGuard(t *testing.T) {
	a := newTestAPI(newFakeRepo(), newFakeCluster())
	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true}}
	control := &fakeNodeControl{}
	a.NodeControl = control
	w := do(a.ExternalHandler(), "POST", nodeTaskPath, `{"action":"approve","name":"x","sshTarget":"-exec","confirmMaintenance":true}`, jsonHeader)
	if w.Code != 400 || control.calls != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		err  error
		code int
	}{{nodecontrol.ErrBusy, 409}, {errors.New("private host detail"), 503}} {
		control.err = tc.err
		w := do(a.ExternalHandler(), "POST", nodeTaskPath, nodeTaskBody, jsonHeader)
		if w.Code != tc.code {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	guard := NodeMaintenanceGuard(control)
	if guard(context.Background()) == nil {
		t.Fatal("host failure permitted start")
	}
	control.err = nil
	control.tasks = []nodecontrol.Task{{State: "running"}}
	if guard(context.Background()) == nil {
		t.Fatal("maintenance permitted start")
	}
	control.tasks[0].State = "failed"
	if err := guard(context.Background()); err != nil {
		t.Fatal(err)
	}
	control.tasks[0].State = "succeeded"
	w = do(a.ExternalHandler(), "POST", nodeTaskPath+"/task/retry", "", jsonHeader)
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
}

type limitedFakeNodeControl struct{ fakeNodeControl }

func (*limitedFakeNodeControl) Actions() []string { return []string{"approve"} }

func TestLimitedNodeControlRefusesActionsItCannotRun(t *testing.T) {
	a := newTestAPI(newFakeRepo(), newFakeCluster())
	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true}}
	control := &limitedFakeNodeControl{fakeNodeControl{tasks: []nodecontrol.Task{}}}
	a.NodeControl = control
	w := do(a.ExternalHandler(), "GET", "/api/v1/settings/node-control", "", nil)
	var list struct{ Actions []string }
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || strings.Join(list.Actions, ",") != "approve" {
		t.Fatalf("panel cannot tell which actions run: %s", w.Body.String())
	}
	w = do(a.ExternalHandler(), "POST", nodeTaskPath, `{"action":"doctor"}`, jsonHeader)
	if w.Code != 409 || decodeErr(t, w) != "host_action_unsupported" || control.calls != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = do(a.ExternalHandler(), "POST", nodeTaskPath, nodeTaskBody, jsonHeader)
	if w.Code != 202 || control.calls != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestNodeControlRequiresFreshOwnerProof(t *testing.T) {
	repo := newFakeRepo()
	a := newTestAPI(repo, newFakeCluster())
	p := &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true, ViaSession: true}
	repo.passkeyCreds["owner-key"] = PasskeyCredential{ID: "owner-key", UserID: "owner", UserVerified: true}
	a.External = staticExternal{p: p}
	control := &fakeNodeControl{}
	a.NodeControl = control
	w := do(a.ExternalHandler(), "POST", nodeTaskPath, nodeTaskBody, jsonHeader)
	if w.Code != 403 || decodeErr(t, w) != "reauth_required" || control.calls != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	p.ReauthAt = a.now()
	w = do(a.ExternalHandler(), "POST", nodeTaskPath, nodeTaskBody, jsonHeader)
	if w.Code != 202 || control.calls != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestConsoleMoveNeedsAReachableAdminConsoleTheOwnerCanSignInTo(t *testing.T) {
	repo := newFakeRepo()
	a := newTestAPI(repo, newFakeCluster())
	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true}}
	control := &fakeNodeControl{}
	a.NodeControl = control
	resolvable := map[string]bool{}
	a.LookupHost = func(_ context.Context, host string) ([]string, error) {
		if resolvable[host] {
			return []string{"192.0.2.10"}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	start := func(host, body string) string {
		t.Helper()
		r := httptest.NewRequest("POST", nodeTaskPath, strings.NewReader(body))
		r.Host = host
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.ExternalHandler().ServeHTTP(w, r)
		if w.Code == 202 {
			return "started"
		}
		if w.Code != 409 {
			t.Fatalf("%s from %s: %d %s", body, host, w.Code, w.Body.String())
		}
		return decodeErr(t, w)
	}
	const toDomain = `{"action":"domain-set","params":{"domain":"asd.asd"},"confirmMaintenance":true}`
	const panelOnly = `{"action":"connection-configure","params":{"mode":"local","panelHost":"ss.example"},"confirmMaintenance":true}`

	a.RootDomain = "old.example"
	if got := start("op.console.old.example", `{"action":"connection-configure","params":{"mode":"local","panelHost":"console.old.example"},"confirmMaintenance":true}`); got != "started" {
		t.Fatalf("a change that keeps this admin console: %s", got)
	}

	a.RootDomain = ""
	ip := "10.211.55.8:30443"
	if got := start(ip, panelOnly); got != "console_host_missing" {
		t.Fatalf("panel host without admin host on a bare-IP install: %s", got)
	}
	if got := start(ip, toDomain); got != "console_host_unresolved" {
		t.Fatalf("unresolvable new admin console: %s", got)
	}
	resolvable["op.console.asd.asd"] = true
	repo.passkeyCreds["owner-key"] = PasskeyCredential{ID: "owner-key", UserID: "owner", UserVerified: true}
	if got := start(ip, toDomain); got != "console_move_needs_sign_in" {
		t.Fatalf("only a passkey, which the new panel hostname cannot use: %s", got)
	}
	repo.totps = map[string]TOTPRecord{"owner": {UserID: "owner"}}
	if got := start(ip, toDomain); got != "started" {
		t.Fatalf("TOTP signs in anywhere: %s", got)
	}
	if control.calls != 2 {
		t.Fatalf("refused changes reached the host: %d starts", control.calls)
	}
}

func TestPanelUpdateInstallsOnlyTheCheckedMainCommit(t *testing.T) {
	checked := strings.Repeat("a", 40)
	repo := newFakeRepo()
	a := newTestAPI(repo, newFakeCluster())
	a.External = staticExternal{p: &Principal{UserID: "actor", Role: "owner", ViaAdminAccess: true}}
	control := &fakeNodeControl{}
	a.NodeControl = control
	start := func(commit string) int {
		body := `{"action":"update","params":{"commit":"` + commit + `"},"confirmMaintenance":true}`
		return do(a.ExternalHandler(), "POST", nodeTaskPath, body, jsonHeader).Code
	}

	if code := start(checked); code != 409 || control.calls != 0 {
		t.Fatalf("with no recorded check: %d, %d starts; want 409 and none", code, control.calls)
	}
	report, _ := json.Marshal(updates.StatusReport{CheckedAt: time.Now(), Components: []updates.ComponentStatus{{Name: "felis-api", Latest: checked, State: "update"}}})
	repo.settings[updates.StatusKey] = report
	if code := start(strings.Repeat("b", 40)); code != 409 || control.calls != 0 {
		t.Fatalf("another commit: %d, %d starts; want 409 and none", code, control.calls)
	}
	if code := start(checked); code != 202 || control.calls != 1 {
		t.Fatalf("the checked commit: %d, %d starts; want 202 and one", code, control.calls)
	}
}
