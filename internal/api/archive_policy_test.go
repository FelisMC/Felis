package api

import (
	"net/http"
	"testing"
	"time"

	"felis.lolicon.best/internal/reaper"
)

func archiveAPI() (*API, *fakeRepo) {
	repo := newFakeRepo()
	a := newTestAPI(repo, newFakeCluster())
	host := reaper.DefaultConfig()
	host.ManualCooldown = time.Hour
	a.ArchivePolicy = &ArchivePolicy{Repo: repo, Host: host, HostAudit: 365 * 24 * time.Hour}
	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true}}
	return a, repo
}

const archivePath = "/api/v1/settings/archive-policy"

func TestArchivePolicyRoutesAreOwnerOnly(t *testing.T) {
	for _, role := range []string{"user", "admin"} {
		a, repo := archiveAPI()
		a.External = staticExternal{p: &Principal{UserID: "x", Role: role, ViaAdminAccess: role == "admin"}}
		for _, method := range []string{"GET", "PUT", "DELETE"} {
			if w := do(a.ExternalHandler(), method, archivePath, `{}`, jsonHeader); w.Code != http.StatusForbidden {
				t.Errorf("%s %s = %d", role, method, w.Code)
			}
		}
		if len(repo.settings) != 0 {
			t.Fatalf("%s wrote the policy", role)
		}
	}
}
