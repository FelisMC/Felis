package api

import (
	"net/http"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
)

func TestInternalRestoreRebuildsAWorld(t *testing.T) {
	const path = "/api/v1/internal/servers/survival/restore"
	mk := func() (*API, *fakeRepo, *fakeCluster, *fakeRestorer) {
		repo := newFakeRepo()
		repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner1"}
		repo.backups = []fakeBackup{
			{view: BackupView{ID: "bk-1", ServerName: "survival", FormerOwner: "owner1", Status: "present", CreatedAt: time.Unix(1_700_000_000, 0)}, ref: "/backups/1.tar.gz", sha256: "fedcba98"},
			{view: BackupView{ID: "bk-2", ServerName: "survival", FormerOwner: "owner1", Status: "present", CreatedAt: time.Unix(1_700_050_000, 0)}, ref: "/backups/2.tar.gz", sha256: "01234567", sinceRebuild: true},
		}
		cl := newFakeCluster()
		cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: "Stopped", DesiredState: string(v1alpha1.DesiredStopped)}
		cl.noWorld["survival"] = true
		restorer := &fakeRestorer{}
		a := newTestAPI(repo, cl)
		a.Internal = okInternal{caller: CallerOps}
		a.Restorer = restorer
		return a, repo, cl, restorer
	}

	a, repo, cl, restorer := mk()
	w := do(a.InternalHandler(), "POST", path, "", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("restore = %d %s", w.Code, w.Body.String())
	}
	if restorer.calls != 1 || restorer.gotSHA256 != "fedcba98" {
		t.Fatalf("restorer calls=%d sha256=%q, want 1 and fedcba98", restorer.calls, restorer.gotSHA256)
	}
	if len(cl.ensured) != 1 || cl.ensured[0] != "survival" {
		t.Errorf("world volume ensured for %v", cl.ensured)
	}
	if len(cl.acquired) != 1 || cl.acquired[0] != "survival:restore" {
		t.Errorf("world lock = %v", cl.acquired)
	}
	if len(repo.audits) != 1 || repo.audits[0].Action != "backup.restore" || repo.audits[0].Actor != "restore-host" {
		t.Errorf("audit = %+v", repo.audits)
	}

	a, _, cl, restorer = mk()
	cl.byName["survival"].Ready, cl.byName["survival"].DesiredState = true, string(v1alpha1.DesiredRunning)
	if w = do(a.InternalHandler(), "POST", path, "", nil); w.Code != http.StatusConflict || restorer.calls != 0 || len(cl.ensured) != 0 {
		t.Errorf("a running server = %d %s (restores %d, ensured %v)", w.Code, w.Body.String(), restorer.calls, cl.ensured)
	}

	for _, desired := range []v1alpha1.DesiredState{v1alpha1.DesiredRunning, v1alpha1.DesiredStopped} {
		a, repo, cl, restorer = mk()
		repo.restoredSinceRebuild = map[string]string{"survival": "bk-0"}
		cl.byName["survival"].Ready, cl.byName["survival"].DesiredState = desired == v1alpha1.DesiredRunning, string(desired)
		if w = do(a.InternalHandler(), "POST", path, "", nil); w.Code != http.StatusOK || restorer.calls != 0 {
			t.Errorf("a %s server restored by hand since the rebuild = %d %s (restores %d)", desired, w.Code, w.Body.String(), restorer.calls)
		}
	}

	a, repo, cl, restorer = mk()
	repo.backups[0].view.FormerOwner = "previous-owner"
	if w = do(a.InternalHandler(), "POST", path, "", nil); w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" || restorer.calls != 0 || len(cl.ensured) != 0 {
		t.Errorf("previous owner's backup = %d %s (restores %d, ensured %v)", w.Code, w.Body.String(), restorer.calls, cl.ensured)
	}

	a, repo, _, restorer = mk()
	repo.backups = nil
	if w = do(a.InternalHandler(), "POST", path, "", nil); w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" || restorer.calls != 0 {
		t.Errorf("no backup = %d %s", w.Code, w.Body.String())
	}

	used := time.Unix(1_700_100_000, 0).UTC()
	for _, tc := range []struct {
		firstRunEnded time.Time
		status, calls int
	}{
		{used.Add(-time.Hour), http.StatusConflict, 0},
		{used.Add(time.Hour), http.StatusAccepted, 1},
	} {
		a, repo, _, restorer = mk()
		repo.worldChanged = map[string]time.Time{"survival": used}
		w = do(a.InternalHandler(), "POST", path+"?unless_used_since="+tc.firstRunEnded.Format(time.RFC3339), "", nil)
		if w.Code != tc.status || restorer.calls != tc.calls {
			t.Errorf("a server last used at %s, for a rebuild that first ended at %s = %d %s (restores %d)", used, tc.firstRunEnded, w.Code, w.Body.String(), restorer.calls)
		}
		if tc.status == http.StatusConflict && decodeErr(t, w) != "world_in_use" {
			t.Errorf("a server used since = %s", w.Body.String())
		}
	}

	a, _, _, _ = mk()
	if w = do(a.InternalHandler(), "POST", "/api/v1/internal/servers/ghost/restore", "", nil); w.Code != http.StatusNotFound {
		t.Errorf("an unknown server = %d %s", w.Code, w.Body.String())
	}
}
