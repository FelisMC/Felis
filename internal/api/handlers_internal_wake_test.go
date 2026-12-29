package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const wakeUUID = "11111111-2222-3333-4444-555555555555"

func newInternalWakeAPI(policy string) (*API, *fakeCluster) {
	repo := newFakeRepo()
	cl := newFakeCluster()
	cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: "Stopped", AutostartPolicy: policy}
	return newTestAPI(repo, cl), cl
}

func internalWake(api *API, body string) *httptest.ResponseRecorder {
	return do(api.InternalHandler(), "POST", "/api/v1/internal/servers/survival/wake", body, nil)
}

func TestUnconfirmedAdminLinkGivesNoStaffStandingInGame(t *testing.T) {
	api, cl := newInternalWakeAPI("ownerOnly")
	cl.list = []ServerInfo{*cl.byName["survival"]}
	repo := api.Repo.(*fakeRepo)
	repo.seedUser(UserView{ID: "u-admin", Username: "admin", Role: "admin"})
	if err := repo.LinkAccount(context.Background(), "u-admin", wakeUUID, authSourceMojang); err != nil {
		t.Fatal(err)
	}
	body := `{"mc_uuid":"` + wakeUUID + `"}`
	if w := internalWake(api, body); w.Code != http.StatusForbidden || decodeErr(t, w) != "link_unconfirmed" {
		t.Fatalf("wake with an unconfirmed admin link = %d %s, want 403 link_unconfirmed", w.Code, w.Body.String())
	}
	menu := do(api.InternalHandler(), "GET", "/api/v1/internal/player/menu-access/"+wakeUUID, "", nil)
	if menu.Code != http.StatusOK || !strings.Contains(menu.Body.String(), `"survival":"link_unconfirmed"`) {
		t.Fatalf("menu of an unconfirmed admin link = %d %s, want the wake's reason", menu.Code, menu.Body.String())
	}
	delete(repo.linkUnconfirmed, wakeUUID)
	if w := internalWake(api, body); w.Code != http.StatusAccepted {
		t.Fatalf("confirmed admin link = %d %s, want 202", w.Code, w.Body.String())
	}
}

func TestAProtectedServerStartsForPlayersByItsStartPolicy(t *testing.T) {
	body := `{"mc_uuid":"` + wakeUUID + `"}`
	for policy, want := range map[string]int{"public": http.StatusAccepted, "ownerOnly": http.StatusForbidden} {
		api, _ := newInternalWakeAPI(policy)
		api.Repo.(*fakeRepo).byName["survival"] = &ServerRecord{Name: "survival", Protected: true}
		if w := internalWake(api, body); w.Code != want {
			t.Errorf("join of a protected %s server = %d %s, want %d", policy, w.Code, w.Body.String(), want)
		}
	}
}

func TestARefusedJoinNamesWhoCanStartTheServer(t *testing.T) {
	for _, c := range []struct {
		name, mode, policy string
		rec                ServerRecord
		want               string
	}{
		{"unclaimed", ModeCommunity, "ownerOnly", ServerRecord{}, "wake_unclaimed"},
		{"protected without an owner", ModeCommunity, "ownerOnly", ServerRecord{Protected: true}, "wake_staff_only"},
		{"team server without an owner", ModeTeam, "ownerOnly", ServerRecord{}, "wake_staff_only"},
		{"wake list", ModeTeam, "allowlist", ServerRecord{}, "wake_not_listed"},
		{"wake list of an owned server", ModeCommunity, "allowlist", ServerRecord{OwnerID: "u-owner"}, "wake_not_listed"},
		{"someone else's server", ModeCommunity, "ownerOnly", ServerRecord{OwnerID: "u-owner"}, "wake_owner_only"},
	} {
		api, cl := newInternalWakeAPI(c.policy)
		api.DefaultMode = c.mode
		c.rec.Name = "survival"
		api.Repo.(*fakeRepo).byName["survival"] = &c.rec
		w := internalWake(api, `{"mc_uuid":"`+wakeUUID+`"}`)
		if w.Code != http.StatusForbidden || decodeErr(t, w) != c.want || cl.desired["survival"] != "" {
			t.Errorf("%s: join = %d %s, desired %q; want 403 %s and no start", c.name, w.Code, w.Body.String(), cl.desired["survival"], c.want)
		}
	}
}

func TestAJoinDoesNotStartAServerWhoseWorldIsBeingRemoved(t *testing.T) {
	api, cl := newInternalWakeAPI("public")
	rec := &ServerRecord{Name: "survival", OwnerID: "u-owner", RemovalStarted: true}
	api.Repo.(*fakeRepo).byName["survival"] = rec
	body := `{"mc_uuid":"` + wakeUUID + `"}`
	w := internalWake(api, body)
	if w.Code != http.StatusConflict || decodeErr(t, w) != "world_reclaiming" || cl.desired["survival"] != "" {
		t.Fatalf("join during the removal = %d %s, desired %q; want 409 world_reclaiming and no start", w.Code, w.Body.String(), cl.desired["survival"])
	}
	rec.Idle, rec.RemovalStarted = &IdleNotice{}, false
	if w := internalWake(api, body); w.Code != http.StatusAccepted {
		t.Fatalf("join of a server whose removal is only announced = %d %s, want 202", w.Code, w.Body.String())
	}
}

func TestAJoinWaitsForABackupAndIsRefusedDuringARestore(t *testing.T) {
	for _, c := range []struct {
		kind, want string
		status     int
	}{
		{"backup", "world_busy", http.StatusTooManyRequests},
		{"restore", "maintenance_in_progress", http.StatusConflict},
	} {
		api, cl := newInternalWakeAPI("public")
		cl.wakeErr["survival"] = &MaintenanceBusyError{Kind: c.kind}
		w := internalWake(api, `{"mc_uuid":"`+wakeUUID+`"}`)
		if w.Code != c.status || decodeErr(t, w) != c.want {
			t.Errorf("join during a %s = %d %s, want %d %s", c.kind, w.Code, w.Body.String(), c.status, c.want)
		}
	}
}

type claimingRepo struct {
	*fakeRepo
	recorded []string
}

func (r *claimingRepo) ClaimServer(ctx context.Context, name, userID string) (bool, error) {
	r.recorded = slices.Clone(r.restored)
	return r.fakeRepo.ClaimServer(ctx, name, userID)
}

func TestAClaimInGameRecordsAFinishedRestoreFirst(t *testing.T) {
	api, _ := newInternalWakeAPI("public")
	repo := &claimingRepo{fakeRepo: api.Repo.(*fakeRepo)}
	api.Repo = repo
	repo.seedUser(UserView{ID: "u-player", Username: "player", Role: "user"})
	if err := repo.LinkAccount(context.Background(), "u-player", wakeUUID, authSourceMojang); err != nil {
		t.Fatal(err)
	}
	repo.quota["u-player"], repo.claimOK["survival"] = true, true
	api.JobStatus = &fakeJobStatus{jobs: []AsyncJob{
		{Kind: "restore", State: string(JobStateSucceeded), Server: "survival", RestoreRef: "ref-old"},
	}}
	w := do(api.InternalHandler(), "POST", "/api/v1/internal/servers/survival/claim", `{"mc_uuid":"`+wakeUUID+`"}`, nil)
	if w.Code != http.StatusOK || !slices.Equal(repo.recorded, []string{"survival<-ref-old"}) {
		t.Fatalf("claim = %d %s, restores recorded before it %v; want the finished one", w.Code, w.Body.String(), repo.recorded)
	}
}
