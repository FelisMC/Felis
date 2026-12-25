package api

import (
	"context"
	"net/http"
	"net/http/httptest"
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
	api, _ := newInternalWakeAPI("ownerOnly")
	repo := api.Repo.(*fakeRepo)
	repo.seedUser(UserView{ID: "u-admin", Username: "admin", Role: "admin"})
	if err := repo.LinkAccount(context.Background(), "u-admin", wakeUUID, authSourceMojang); err != nil {
		t.Fatal(err)
	}
	body := `{"mc_uuid":"` + wakeUUID + `"}`
	if w := internalWake(api, body); w.Code != http.StatusForbidden {
		t.Fatalf("unconfirmed admin link woke the server: %d %s", w.Code, w.Body.String())
	}
	delete(repo.linkUnconfirmed, wakeUUID)
	if w := internalWake(api, body); w.Code != http.StatusAccepted {
		t.Fatalf("confirmed admin link = %d %s, want 202", w.Code, w.Body.String())
	}
}
