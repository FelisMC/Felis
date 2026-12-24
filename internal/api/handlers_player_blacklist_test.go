package api

import (
	"net/http"
	"testing"
)

func TestPlayerBlacklistRoutesAreOwnerOnly(t *testing.T) {
	const (
		listed = "11111111-1111-4111-8111-111111111111"
		path   = "/api/v1/settings/player-blacklist"
	)
	for _, role := range []string{"user", "admin"} {
		repo := newFakeRepo()
		repo.blacklist[listed] = true
		a := newTestAPI(repo, newFakeCluster())
		a.External = staticExternal{p: &Principal{UserID: "x", Role: role, ViaAdminAccess: role == "admin"}}
		for _, c := range []struct{ method, target, body string }{
			{"GET", path, ""},
			{"POST", path, `{"source":"mojang","player":"22222222-2222-4222-8222-222222222222","reason":"griefing"}`},
			{"DELETE", path + "/" + listed, ""},
		} {
			if w := do(a.ExternalHandler(), c.method, c.target, c.body, jsonHeader); w.Code != http.StatusForbidden {
				t.Errorf("%s %s = %d, want 403", role, c.method, w.Code)
			}
		}
		if len(repo.blacklist) != 1 || !repo.blacklist[listed] {
			t.Fatalf("%s changed the blacklist: %v", role, repo.blacklist)
		}
	}
}
