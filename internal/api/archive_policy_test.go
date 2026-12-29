package api

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"felis.lolicon.best/internal/archivepolicy"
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

func TestAnUnreadablePolicyRemovesNothing(t *testing.T) {
	for name, spoil := range map[string]func(*fakeRepo){
		"failed read": func(r *fakeRepo) { r.failGetSetting = errors.New("connection reset") },
		"invalid row": func(r *fakeRepo) { r.settings[archivepolicy.Key] = []byte(`{"manualKeep":-1}`) },
	} {
		a, repo := archiveAPI()
		spoil(repo)
		if rc, err := a.ArchivePolicy.Limits(t.Context()); err == nil {
			t.Errorf("%s: backups are pruned to %d", name, rc.ManualKeep)
		}
		if kept := a.ArchivePolicy.Audit(t.Context()); kept != 0 {
			t.Errorf("%s: audit rows older than %v are removed", name, kept)
		}
	}
}

func TestAPolicySavedByAnEarlierReleaseStaysInForce(t *testing.T) {
	a, repo := archiveAPI()
	repo.settings[archivepolicy.Key] = []byte(`{"manualKeep":4,"manualRetentionDays":20,"manualCooldownMinutes":5,"scheduledEveryHours":12,
		"scheduledKeep":30,"scheduledRetentionDays":60,"releasedRetentionDays":120,"maxStoreGiB":0,"auditRetentionDays":0}`)
	if rc, err := a.ArchivePolicy.Limits(t.Context()); err != nil || rc.ScheduledKeep != 30 || rc.TaskKeep != 30 {
		t.Fatalf("limits = %d daily and %d task backups (%v), want the saved 30 for each", rc.ScheduledKeep, rc.TaskKeep, err)
	}
}

func TestResettingAnUnreadablePolicyRestoresTheHostLimits(t *testing.T) {
	a, repo := archiveAPI()
	repo.settings[archivepolicy.Key] = []byte(`{"manualKeep":-1}`)
	if w := do(a.ExternalHandler(), "GET", archivePath, "", nil); w.Code != http.StatusInternalServerError || decodeErr(t, w) != "archive_policy_unreadable" {
		t.Fatalf("GET = %d %s, want 500 archive_policy_unreadable", w.Code, w.Body.String())
	}
	if w := do(a.ExternalHandler(), "DELETE", archivePath, "", jsonHeader); w.Code != http.StatusOK {
		t.Fatalf("DELETE = %d %s, want 200", w.Code, w.Body.String())
	}
	if rc, err := a.ArchivePolicy.Limits(t.Context()); err != nil || rc.ManualKeep != a.ArchivePolicy.Host.ManualKeep {
		t.Fatalf("limits after the reset = %d (%v), want felis.toml's %d", rc.ManualKeep, err, a.ArchivePolicy.Host.ManualKeep)
	}
}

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
