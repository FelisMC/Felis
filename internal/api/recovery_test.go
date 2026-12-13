package api

import (
	"net/http"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
)

func crashStoppedServer() *ServerInfo {
	return &ServerInfo{Name: "survival", AutostartPolicy: "public",
		DesiredState: string(v1alpha1.DesiredStopped), Phase: string(v1alpha1.PhaseStopped),
		AutoStop: &AutoStopInfo{Reason: v1alpha1.StopCrashLimit}, CrashStopped: true}
}

func TestACrashStoppedServerStartsOnlyByItsOwnerOrAnAdmin(t *testing.T) {
	mk := func(p *Principal) (*API, *fakeCluster) {
		repo := newFakeRepo()
		repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner1"}
		cl := newFakeCluster()
		cl.byName["survival"] = crashStoppedServer()
		api := newTestAPI(repo, cl)
		api.External = staticExternal{p: p}
		return api, cl
	}
	api, cl := mk(&Principal{UserID: "stranger", Role: "user"})
	w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil)
	if w.Code != http.StatusConflict || decodeErr(t, w) != "start_failed" {
		t.Fatalf("a player on a public server: %d %s, want 409 start_failed", w.Code, w.Body.String())
	}
	if _, set := cl.desired["survival"]; set {
		t.Fatal("the refused wake started the server")
	}
	for _, p := range []*Principal{{UserID: "owner1", Role: "user"}, {UserID: "staff", Role: "admin", ViaAdminAccess: true}} {
		api, cl := mk(p)
		if w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusAccepted {
			t.Fatalf("%s (%s): %d %s, want 202", p.UserID, p.Role, w.Code, w.Body.String())
		}
		if cl.desired["survival"] != v1alpha1.DesiredRunning {
			t.Fatalf("%s did not start it", p.UserID)
		}
	}
}

func TestAJoinDoesNotWakeACrashStoppedServer(t *testing.T) {
	api, cl := newInternalWakeAPI("public")
	cl.byName["survival"] = crashStoppedServer()
	w := internalWake(api, `{"mc_uuid":"`+wakeUUID+`"}`)
	if w.Code != http.StatusConflict || decodeErr(t, w) != "start_failed" {
		t.Fatalf("code = %d body %s, want 409 start_failed", w.Code, w.Body.String())
	}
	if _, set := cl.desired["survival"]; set {
		t.Fatal("a join started a server that stopped for crashing")
	}
	held := crashStoppedServer()
	held.AutoStop, held.CrashStopped = &AutoStopInfo{Reason: v1alpha1.StopHostRestart}, false
	cl.byName["survival"] = held
	if w := internalWake(api, `{"mc_uuid":"`+wakeUUID+`"}`); w.Code != http.StatusAccepted {
		t.Fatalf("a server held back after a host restart: %d %s, want a join to wake it", w.Code, w.Body.String())
	}
}
