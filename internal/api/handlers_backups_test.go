package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
)

func TestListBackups(t *testing.T) {
	mk := func() *API {
		repo := newFakeRepo()
		repo.backups = []fakeBackup{
			{view: BackupView{ID: "b1", ServerName: "alpha", FormerOwner: "owner1",
				Status: "present", Reason: "inactive_15d", SizeBytes: 100,
				CreatedAt: time.Unix(1_699_000_000, 0), ExpiresAt: time.Unix(1_706_000_000, 0)}, ref: "ref-b1"},
			{view: BackupView{ID: "b2", ServerName: "beta", FormerOwner: "owner2",
				Status: "present", Reason: "manual", SizeBytes: 200,
				CreatedAt: time.Unix(1_699_500_000, 0), ExpiresAt: time.Unix(1_706_000_000, 0)}, ref: "ref-b2"},
			{view: BackupView{ID: "b3", ServerName: "gamma", FormerOwner: "owner1",
				Status: "deleted", Reason: "manual", SizeBytes: 50,
				CreatedAt: time.Unix(1_698_000_000, 0), ExpiresAt: time.Unix(1_705_000_000, 0)}, ref: "ref-b3"},
		}
		return newTestAPI(repo, newFakeCluster())
	}

	list := func(t *testing.T, w *httptest.ResponseRecorder) []BackupView {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
		}
		var resp struct {
			Backups []BackupView `json:"backups"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("body not JSON: %v (%s)", err, w.Body.String())
		}
		return resp.Backups
	}
	ids := func(vs []BackupView) map[string]bool {
		m := map[string]bool{}
		for _, v := range vs {
			m[v.ID] = true
		}
		return m
	}

	t.Run("user sees only own former-owned present backups", func(t *testing.T) {
		api := mk()
		api.External = staticExternal{p: &Principal{UserID: "owner1", Role: "user"}}
		got := ids(list(t, do(api.ExternalHandler(), "GET", "/api/v1/backups", "", nil)))
		// b2 belongs to owner2; b3 is owner1's but deleted — neither is visible.
		if !got["b1"] || got["b2"] || got["b3"] || len(got) != 1 {
			t.Fatalf("owner1 scope = %v, want {b1}", got)
		}
	})

	t.Run("user with no backups -> empty array, never null", func(t *testing.T) {
		api := mk()
		api.External = staticExternal{p: &Principal{UserID: "stranger", Role: "user"}}
		w := do(api.ExternalHandler(), "GET", "/api/v1/backups", "", nil)
		vs := list(t, w)
		if vs == nil || len(vs) != 0 {
			t.Fatalf("empty scope = %v, want a non-nil empty slice", vs)
		}
	})

	admin := &Principal{UserID: "admin1", Role: "admin", ViaAdminAccess: true}
	total := func(t *testing.T, w *httptest.ResponseRecorder) int {
		t.Helper()
		var resp struct {
			Total *int `json:"total"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Total == nil {
			t.Fatalf("body carries no total: %v (%s)", err, w.Body.String())
		}
		return *resp.Total
	}

	t.Run("server filter narrows inside the scope, never past it", func(t *testing.T) {
		api := mk()
		api.External = staticExternal{p: admin}
		w := do(api.ExternalHandler(), "GET", "/api/v1/backups?server=beta", "", nil)
		if got := ids(list(t, w)); !got["b2"] || len(got) != 1 || total(t, w) != 1 {
			t.Fatalf("admin ?server=beta = %v (total %d), want {b2} of 1", got, total(t, w))
		}
		api.External = staticExternal{p: &Principal{UserID: "owner1", Role: "user"}}
		w = do(api.ExternalHandler(), "GET", "/api/v1/backups?server=beta", "", nil)
		if got := ids(list(t, w)); len(got) != 0 || total(t, w) != 0 {
			t.Fatalf("owner1 ?server=beta = %v (total %d), want nothing: beta's backup is owner2's", got, total(t, w))
		}
	})

	t.Run("backup_ref never serialized", func(t *testing.T) {
		api := mk()
		api.External = staticExternal{p: &Principal{UserID: "admin1", Role: "admin", ViaAdminAccess: true}}
		body := do(api.ExternalHandler(), "GET", "/api/v1/backups", "", nil).Body.String()
		if strings.Contains(body, "backup_ref") || strings.Contains(body, "ref-b") {
			t.Fatalf("response leaked the internal backup_ref: %s", body)
		}
	})
}

func TestRestoreBackup(t *testing.T) {
	owner := &Principal{UserID: "owner1", Email: "owner1@example.net", Role: "user"}

	mk := func() (*API, *fakeRepo, *fakeCluster, *fakeRestorer) {
		repo := newFakeRepo()
		repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner1"}
		repo.backups = []fakeBackup{
			{view: BackupView{ID: "bk1", ServerName: "survival", FormerOwner: "owner1",
				Status: "present", Reason: "inactive_15d", SizeBytes: 1024,
				CreatedAt: time.Unix(1_699_000_000, 0), ExpiresAt: time.Unix(1_706_000_000, 0)}, ref: "ref-bk1"},
		}
		cl := newFakeCluster()
		cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: "Stopped",
			Ready: false, DesiredState: string(v1alpha1.DesiredStopped)}
		restorer := &fakeRestorer{}
		api := newTestAPI(repo, cl)
		api.Restorer = restorer
		return api, repo, cl, restorer
	}

	const path = "/api/v1/servers/survival/restore-backup"

	t.Run("former owner restores -> 202 + restorer + audit", func(t *testing.T) {
		api, repo, _, restorer := mk()
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202 (%s)", w.Code, w.Body.String())
		}
		var resp struct {
			Name     string `json:"name"`
			Status   string `json:"status"`
			BackupID string `json:"backup_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("body not JSON: %v (%s)", err, w.Body.String())
		}
		if resp.Name != "survival" || resp.Status != "restoring" || resp.BackupID != "bk1" {
			t.Fatalf("unexpected response %+v", resp)
		}
		if restorer.calls != 1 || restorer.gotName != "survival" || restorer.gotRef != "ref-bk1" {
			t.Fatalf("restorer saw (calls=%d,%q,%q), want (1,survival,ref-bk1)",
				restorer.calls, restorer.gotName, restorer.gotRef)
		}
		if len(repo.audits) != 1 || repo.audits[0].Action != "backup.restore" || repo.audits[0].Actor != "owner1@example.net" {
			t.Fatalf("audit not written as expected: %+v", repo.audits)
		}
	})

	t.Run("admin restores another's world -> 202", func(t *testing.T) {
		api, _, _, restorer := mk()
		api.External = staticExternal{p: &Principal{UserID: "admin1", Email: "admin1@example.net",
			Role: "admin", ViaAdminAccess: true}}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202 (%s)", w.Code, w.Body.String())
		}
		if restorer.calls != 1 {
			t.Fatalf("admin restore reached restorer %d times, want 1", restorer.calls)
		}
	})

	t.Run("admin without a chosen backup, only one from before the present ownership -> 404, no restore", func(t *testing.T) {
		api, repo, _, restorer := mk()
		repo.byName["survival"].OwnerID = "newowner"
		repo.byName["survival"].HeldSince = repo.backups[0].view.CreatedAt.Add(time.Hour)
		api.External = staticExternal{p: &Principal{UserID: "admin1", Role: "admin", ViaAdminAccess: true}}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" || restorer.calls != 0 {
			t.Fatalf("code = %d body %s, restores %d; want 404 no_backup and none", w.Code, w.Body.String(), restorer.calls)
		}
	})

	t.Run("non-owner -> 403, no restore", func(t *testing.T) {
		api, _, _, restorer := mk()
		api.External = staticExternal{p: &Principal{UserID: "stranger", Role: "user"}}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", w.Code)
		}
		if restorer.calls != 0 {
			t.Fatal("a forbidden caller must not start a restore")
		}
	})

	t.Run("current owner who is not former_owner -> no backup of theirs, no restore", func(t *testing.T) {
		api, repo, _, restorer := mk()
		repo.byName["survival"].OwnerID = "newowner"
		repo.backups[0].view.FormerOwner = "olduser"
		api.External = staticExternal{p: &Principal{UserID: "newowner", Role: "user"}}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
			t.Fatalf("code = %d body %s, want 404 no_backup (former-owner leak guard)", w.Code, w.Body.String())
		}
		if restorer.calls != 0 {
			t.Fatal("restoring another owner's world must not reach the restorer")
		}
	})

	t.Run("former owner after release -> 403, no restore", func(t *testing.T) {
		api, repo, _, restorer := mk()
		repo.byName["survival"].OwnerID = "newowner"
		api.External = staticExternal{p: owner} // owner1: former_owner, not current owner
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403 (owner gate: former owner is no longer the current owner)", w.Code)
		}
		if restorer.calls != 0 {
			t.Fatal("a released former owner must not restore onto the current owner's server")
		}
	})

	t.Run("unknown server -> 404", func(t *testing.T) {
		api, _, _, _ := mk()
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/missing/restore-backup", "", nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", w.Code)
		}
	})

	t.Run("no present backup -> 404 no_backup", func(t *testing.T) {
		api, repo, _, restorer := mk()
		repo.backups = nil
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
		if restorer.calls != 0 {
			t.Fatal("no backup must not reach the restorer")
		}
	})

	t.Run("only a deleted backup -> 404 no_backup", func(t *testing.T) {
		api, repo, _, _ := mk()
		repo.backups[0].view.Status = "deleted"
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
	})

	t.Run("running server -> 409 not_stopped, no restore", func(t *testing.T) {
		api, _, cl, restorer := mk()
		cl.byName["survival"].Ready = true
		cl.byName["survival"].DesiredState = string(v1alpha1.DesiredRunning)
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusConflict || decodeErr(t, w) != "not_stopped" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
		if restorer.calls != 0 {
			t.Fatal("a running server must not be restored into")
		}
	})

	t.Run("starting server -> 409 not_stopped", func(t *testing.T) {
		// The starting pod already mounts the world PVC, so the stopped gate must refuse.
		api, _, cl, _ := mk()
		cl.byName["survival"].Ready = false
		cl.byName["survival"].DesiredState = string(v1alpha1.DesiredRunning)
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusConflict || decodeErr(t, w) != "not_stopped" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
	})

	t.Run("never-started server gets its world volume before the restore", func(t *testing.T) {
		api, _, cl, restorer := mk()
		cl.noWorld["survival"] = true
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
		if len(cl.ensured) != 1 || cl.ensured[0] != "survival" || restorer.calls != 1 {
			t.Fatalf("volumes created %v, restores %d: want survival's volume, then one restore", cl.ensured, restorer.calls)
		}
	})

	t.Run("an earlier restore is recorded before the next one replaces its Job", func(t *testing.T) {
		api, repo, _, restorer := mk()
		api.JobStatus = &fakeJobStatus{jobs: []AsyncJob{{Kind: "restore", Server: "survival", State: string(JobStateSucceeded), RestoreRef: "ref-earlier"}}}
		restorer.err = otherRestore{}
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusConflict || !slices.Equal(repo.restored, []string{"survival<-ref-earlier"}) {
			t.Fatalf("code = %d body %s, recorded restores %v; want 409 and the one from ref-earlier", w.Code, w.Body.String(), repo.restored)
		}
	})

	t.Run("restorer failure -> 500, not audited", func(t *testing.T) {
		api, repo, _, restorer := mk()
		restorer.err = errors.New("kick-off failed")
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500 (%s)", w.Code, w.Body.String())
		}
		if len(repo.audits) != 0 {
			t.Fatalf("a failed restore must not be audited: %+v", repo.audits)
		}
	})

	t.Run("restorer reports unknown server -> 404", func(t *testing.T) {
		api, _, _, restorer := mk()
		restorer.err = ErrNotFound
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", w.Code)
		}
	})

	// mkTwo adds an older bk2 alongside the latest bk1 to distinguish explicit selection from default restoration.
	mkTwo := func() (*API, *fakeRepo, *fakeCluster, *fakeRestorer) {
		api, repo, cl, restorer := mk()
		repo.backups = append(repo.backups, fakeBackup{view: BackupView{ID: "bk2", ServerName: "survival", FormerOwner: "owner1",
			Status: "present", Reason: "manual", SizeBytes: 2048,
			CreatedAt: time.Unix(1_698_000_000, 0), ExpiresAt: time.Unix(1_706_000_000, 0)}, ref: "ref-bk2"})
		return api, repo, cl, restorer
	}

	jsonHeaders := map[string]string{"Content-Type": "application/json"}

	t.Run("restore by backup_id -> 202, correct BackupRef sent", func(t *testing.T) {
		api, _, _, restorer := mkTwo()
		api.External = staticExternal{p: owner}
		body := `{"backup_id":"bk2"}`
		w := do(api.ExternalHandler(), "POST", path, body, jsonHeaders)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202 (%s)", w.Code, w.Body.String())
		}
		var resp struct {
			Name     string `json:"name"`
			Status   string `json:"status"`
			BackupID string `json:"backup_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("body not JSON: %v (%s)", err, w.Body.String())
		}
		if resp.BackupID != "bk2" {
			t.Fatalf("backup_id = %q, want bk2", resp.BackupID)
		}
		if restorer.gotRef != "ref-bk2" {
			t.Fatalf("restorer ref = %q, want ref-bk2 (proves BackupByID, not LatestBackup)", restorer.gotRef)
		}
	})

	t.Run("restore by backup_id not found -> 404 no_backup", func(t *testing.T) {
		api, _, _, restorer := mkTwo()
		api.External = staticExternal{p: owner}
		body := `{"backup_id":"nonexistent"}`
		w := do(api.ExternalHandler(), "POST", path, body, jsonHeaders)
		if w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
		if restorer.calls != 0 {
			t.Fatal("non-existent backup must not reach the restorer")
		}
	})

	t.Run("restore by backup_id that is deleted -> 404 no_backup", func(t *testing.T) {
		api, repo, _, _ := mkTwo()
		repo.backups[1].view.Status = "deleted"
		api.External = staticExternal{p: owner}
		body := `{"backup_id":"bk2"}`
		w := do(api.ExternalHandler(), "POST", path, body, jsonHeaders)
		if w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
	})

	t.Run("restore by backup_id cross-server -> 403", func(t *testing.T) {
		api, repo, _, _ := mkTwo()
		repo.backups[1].view.ServerName = "creative"
		repo.byName["creative"] = &ServerRecord{Name: "creative", OwnerID: "owner1"}
		api.External = staticExternal{p: owner}
		body := `{"backup_id":"bk2"}`
		w := do(api.ExternalHandler(), "POST", path, body, jsonHeaders)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403: the archive still belongs to the live creative", w.Code)
		}
	})

	t.Run("a deleted server's archive restores into its former owner's server", func(t *testing.T) {
		api, repo, _, restorer := mkTwo()
		repo.backups[1].view.ServerName = "creative"
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, `{"backup_id":"bk2"}`, jsonHeaders)
		if w.Code != http.StatusAccepted || restorer.gotName != "survival" || restorer.gotRef != "ref-bk2" {
			t.Fatalf("code = %d, restored %q from %q (%s), want survival from ref-bk2", w.Code, restorer.gotName, restorer.gotRef, w.Body.String())
		}
	})

	t.Run("another user's deleted-server archive -> 403", func(t *testing.T) {
		api, repo, _, restorer := mkTwo()
		repo.backups[1].view.ServerName = "creative"
		repo.backups[1].view.FormerOwner = "olduser"
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, `{"backup_id":"bk2"}`, jsonHeaders)
		if w.Code != http.StatusForbidden || restorer.calls != 0 {
			t.Fatalf("code = %d, restores %d: want 403 and none", w.Code, restorer.calls)
		}
	})

	t.Run("restore by backup_id that failed a read-back -> 409 backup_corrupt", func(t *testing.T) {
		api, repo, _, restorer := mkTwo()
		repo.backups[1].view.Corrupt = true
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, `{"backup_id":"bk2"}`, jsonHeaders)
		if w.Code != http.StatusConflict || decodeErr(t, w) != "backup_corrupt" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
		if restorer.calls != 0 {
			t.Fatal("a corrupt backup reached the restorer")
		}
	})

	t.Run("no body -> falls back to LatestBackup (backward compat)", func(t *testing.T) {
		api, _, _, restorer := mkTwo()
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "POST", path, "", nil)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202 (%s)", w.Code, w.Body.String())
		}
		if restorer.gotRef != "ref-bk1" {
			t.Fatalf("restorer ref = %q, want ref-bk1 (LatestBackup)", restorer.gotRef)
		}
	})

	t.Run("empty JSON body -> falls back to LatestBackup", func(t *testing.T) {
		api, _, _, restorer := mkTwo()
		api.External = staticExternal{p: owner}
		body := `{}`
		w := do(api.ExternalHandler(), "POST", path, body, jsonHeaders)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202 (%s)", w.Code, w.Body.String())
		}
		if restorer.gotRef != "ref-bk1" {
			t.Fatalf("restorer ref = %q, want ref-bk1 (LatestBackup)", restorer.gotRef)
		}
	})
}

func TestDeleteBackup(t *testing.T) {
	owner := &Principal{UserID: "owner1", Email: "owner1@example.net", Role: "user"}
	admin := &Principal{UserID: "admin1", Email: "admin1@example.net", Role: "admin", ViaAdminAccess: true}
	expires := time.Unix(1_706_000_000, 0)

	mk := func(p *Principal) (*API, *fakeRepo) {
		repo := newFakeRepo()
		repo.backups = []fakeBackup{
			{view: BackupView{ID: "bk1", ServerName: "survival", FormerOwner: "owner1",
				Status: "present", Reason: "manual", SizeBytes: 1024,
				CreatedAt: time.Unix(1_699_000_000, 0), ExpiresAt: expires}, ref: "ref-bk1"},
			{view: BackupView{ID: "bk2", ServerName: "creative", FormerOwner: "owner2",
				Status: "present", Reason: "inactive_15d", SizeBytes: 2048,
				CreatedAt: time.Unix(1_699_500_000, 0), ExpiresAt: expires}, ref: "ref-bk2"},
		}
		api := newTestAPI(repo, newFakeCluster())
		api.External = staticExternal{p: p}
		return api, repo
	}
	del := func(api *API, id string) *httptest.ResponseRecorder {
		return do(api.ExternalHandler(), "DELETE", "/api/v1/backups/"+id, "", nil)
	}
	status := func(repo *fakeRepo, id string) string {
		for _, b := range repo.backups {
			if b.view.ID == id {
				return b.view.Status
			}
		}
		return ""
	}

	t.Run("former owner deletes -> 200, expired, audited", func(t *testing.T) {
		api, repo := mk(owner)
		w := del(api, "bk1")
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("body not JSON: %v (%s)", err, w.Body.String())
		}
		if len(resp) != 2 || resp["id"] != "bk1" || resp["status"] != "expired" {
			t.Fatalf("body = %v, want {id: bk1, status: expired}", resp)
		}
		b := repo.backups[0].view
		if b.Status != "expired" || !b.ExpiresAt.Equal(api.now()) {
			t.Fatalf("row = %s expiring %v, want expired expiring %v", b.Status, b.ExpiresAt, api.now())
		}
		if status(repo, "bk2") != "present" {
			t.Fatal("deleting bk1 touched bk2")
		}
		if n, _ := repo.BackupStoreBytes(t.Context()); n != 2048 {
			t.Fatalf("backup budget counts %d bytes, want 2048", n)
		}
		lw := do(api.ExternalHandler(), "GET", "/api/v1/backups", "", nil)
		if strings.Contains(lw.Body.String(), `"bk1"`) {
			t.Fatalf("deleted backup still listed: %s", lw.Body.String())
		}
		if len(repo.audits) != 1 {
			t.Fatalf("audits = %+v, want one", repo.audits)
		}
		a := repo.audits[0]
		if a.Action != "backup.delete" || a.Actor != "owner1@example.net" || a.ActorUserID != "owner1" || a.ServerName != "survival" {
			t.Fatalf("audit = %+v", a)
		}
		var payload map[string]any
		if err := json.Unmarshal(a.Payload, &payload); err != nil {
			t.Fatalf("payload not JSON: %v (%s)", err, a.Payload)
		}
		if payload["backup_id"] != "bk1" || payload["former_owner"] != "owner1" || payload["size_bytes"] != float64(1024) {
			t.Fatalf("payload = %v", payload)
		}
		if w := del(api, "bk1"); w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
			t.Fatalf("second delete: code = %d body %s, want 404 no_backup", w.Code, w.Body.String())
		}
	})

	t.Run("expires_at already past stays put", func(t *testing.T) {
		api, repo := mk(owner)
		past := api.now().Add(-time.Hour)
		repo.backups[0].view.ExpiresAt = past
		if w := del(api, "bk1"); w.Code != http.StatusOK {
			t.Fatalf("code = %d (%s)", w.Code, w.Body.String())
		}
		if got := repo.backups[0].view.ExpiresAt; !got.Equal(past) {
			t.Fatalf("expires_at = %v, want %v", got, past)
		}
	})

	t.Run("former owner deletes the archive of a name someone else now holds -> 200", func(t *testing.T) {
		api, repo := mk(owner)
		repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner2"}
		if w := del(api, "bk1"); w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
		}
		if status(repo, "bk1") != "expired" {
			t.Fatalf("bk1 = %s, want expired", status(repo, "bk1"))
		}
	})

	t.Run("the name's new owner cannot delete the former owner's archive -> 404", func(t *testing.T) {
		api, repo := mk(&Principal{UserID: "owner2", Email: "owner2@example.net", Role: "user"})
		repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner2"}
		if w := del(api, "bk1"); w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
			t.Fatalf("code = %d body %s, want 404 no_backup", w.Code, w.Body.String())
		}
		if status(repo, "bk1") != "present" {
			t.Fatalf("bk1 = %s, want present", status(repo, "bk1"))
		}
	})

	t.Run("admin deletes another's backup -> 200", func(t *testing.T) {
		api, repo := mk(admin)
		if w := del(api, "bk2"); w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
		}
		if status(repo, "bk2") != "expired" {
			t.Fatalf("bk2 = %s, want expired", status(repo, "bk2"))
		}
	})

	for _, tc := range []struct {
		name string
		p    *Principal
		id   string
		prep func(*fakeRepo)
	}{
		{"another user's backup", owner, "bk2", nil},
		{"unknown id", admin, "nope", nil},
		{"already deleted", admin, "bk1", func(r *fakeRepo) { r.backups[0].view.Status = "deleted" }},
		{"already expired", owner, "bk1", func(r *fakeRepo) { r.backups[0].view.Status = "expired" }},
		{"no user id against no former owner", &Principal{Role: "user"}, "bk1",
			func(r *fakeRepo) { r.backups[0].view.FormerOwner = "" }},
	} {
		t.Run(tc.name+" -> 404 no_backup", func(t *testing.T) {
			api, repo := mk(tc.p)
			if tc.prep != nil {
				tc.prep(repo)
			}
			before := []string{status(repo, "bk1"), status(repo, "bk2")}
			w := del(api, tc.id)
			if w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
				t.Fatalf("code = %d body %s, want 404 no_backup", w.Code, w.Body.String())
			}
			if after := []string{status(repo, "bk1"), status(repo, "bk2")}; after[0] != before[0] || after[1] != before[1] {
				t.Fatalf("statuses %v -> %v, want unchanged", before, after)
			}
			if len(repo.audits) != 0 {
				t.Fatalf("refused delete audited: %+v", repo.audits)
			}
		})
	}

	for _, tc := range []struct {
		name string
		jobs []AsyncJob
		want int
	}{
		{"restore of this backup running", []AsyncJob{{Kind: "restore", State: "running", RestoreRef: "ref-bk1"}}, http.StatusConflict},
		{"restore of another backup running", []AsyncJob{{Kind: "restore", State: "running", RestoreRef: "ref-bk2"}}, http.StatusOK},
		{"snapshot before restoring this backup", []AsyncJob{{Kind: "backup", State: "running",
			ThenRestore: "pending", RestoreBackupID: "bk1"}}, http.StatusConflict},
		{"snapshot done, restore of this backup still to start", []AsyncJob{{Kind: "backup", State: "succeeded",
			ThenRestore: "pending", RestoreBackupID: "bk1"}}, http.StatusConflict},
		{"snapshot before restoring another backup", []AsyncJob{{Kind: "backup", State: "running",
			ThenRestore: "pending", RestoreBackupID: "bk9"}}, http.StatusOK},
		{"restore of this backup started and finished", []AsyncJob{
			{Kind: "restore", State: "succeeded"},
			{Kind: "backup", State: "succeeded", ThenRestore: "started", RestoreBackupID: "bk1"}}, http.StatusOK},
		{"chain abandoned", []AsyncJob{{Kind: "backup", State: "failed",
			ThenRestore: "abandoned", RestoreBackupID: "bk1"}}, http.StatusOK},
		{"restore failed", []AsyncJob{{Kind: "restore", State: "failed"}}, http.StatusOK},
		{"plain backup running", []AsyncJob{{Kind: "backup", State: "running"}}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, repo := mk(owner)
			js := &fakeJobStatus{jobs: tc.jobs}
			api.JobStatus = js
			w := del(api, "bk1")
			if w.Code != tc.want {
				t.Fatalf("code = %d, want %d (%s)", w.Code, tc.want, w.Body.String())
			}
			want := "expired"
			if tc.want == http.StatusConflict {
				want = "present"
				if decodeErr(t, w) != "restore_in_progress" {
					t.Fatalf("error code %q, want restore_in_progress", decodeErr(t, w))
				}
			}
			if status(repo, "bk1") != want {
				t.Fatalf("bk1 = %s, want %s", status(repo, "bk1"), want)
			}
		})
	}

	t.Run("a failover that has not ended keeps its backup", func(t *testing.T) {
		api, repo := mk(owner)
		dist := &fakeDistribution{needed: "ref-bk1"}
		api.Distribution = dist
		if w := del(api, "bk1"); w.Code != http.StatusConflict || decodeErr(t, w) != "restore_in_progress" || status(repo, "bk1") != "present" {
			t.Fatalf("code = %d body %s, bk1 %s; want 409 and the backup kept", w.Code, w.Body.String(), status(repo, "bk1"))
		}
		dist.needed = "ref-bk2"
		if w := del(api, "bk1"); w.Code != http.StatusOK || status(repo, "bk1") != "expired" {
			t.Fatalf("after the failover: code = %d body %s, bk1 %s", w.Code, w.Body.String(), status(repo, "bk1"))
		}
	})

	t.Run("deleted by someone else after the lookup -> 404, not audited", func(t *testing.T) {
		api, repo := mk(owner)
		api.Repo = expireFails{repo, ErrNotFound}
		if w := del(api, "bk1"); w.Code != http.StatusNotFound || decodeErr(t, w) != "no_backup" {
			t.Fatalf("code = %d body %s, want 404 no_backup", w.Code, w.Body.String())
		}
		if len(repo.audits) != 0 {
			t.Fatalf("lost race audited: %+v", repo.audits)
		}
	})

	t.Run("expire fails -> 500, not audited", func(t *testing.T) {
		api, repo := mk(owner)
		api.Repo = expireFails{repo, errors.New("connection reset")}
		if w := del(api, "bk1"); w.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500 (%s)", w.Code, w.Body.String())
		}
		if len(repo.audits) != 0 {
			t.Fatalf("failed delete audited: %+v", repo.audits)
		}
	})

	t.Run("job status error -> 500, kept", func(t *testing.T) {
		api, repo := mk(owner)
		api.JobStatus = &fakeJobStatus{err: errors.New("apiserver down")}
		if w := del(api, "bk1"); w.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500 (%s)", w.Code, w.Body.String())
		}
		if status(repo, "bk1") != "present" || len(repo.audits) != 0 {
			t.Fatalf("bk1 = %s audits %d, want present and none", status(repo, "bk1"), len(repo.audits))
		}
	})
}

func TestManagerIsRefusedBackupsFromBeforeThePresentOwnership(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Stopped", false)
	if _, err := repo.UpsertServerCollaborator(context.Background(), "survival", "u-srv-owner", "u-mgr", CollabRoleManager, "u-srv-owner"); err != nil {
		t.Fatal(err)
	}
	held := repo.backups[0].view.CreatedAt.Add(time.Hour)
	repo.byName["survival"].HeldSince = held
	repo.backups = append(repo.backups, fakeBackup{
		view: BackupView{ID: "bk2", ServerName: "survival", FormerOwner: "u-srv-owner", Status: "present", CreatedAt: held.Add(time.Hour)},
		ref:  "/archives/survival-bk2.tar.gz",
	})
	ext.set(&Principal{UserID: "u-mgr", Role: "user"}, nil)
	h := a.ExternalHandler()
	for _, c := range []struct {
		path, method, body string
		want               int
	}{
		{"/api/v1/backups/bk1", "DELETE", "", http.StatusNotFound},
		{"/api/v1/servers/survival/backups/bk1/export", "POST", "", http.StatusNotFound},
		{"/api/v1/servers/survival/restore-backup", "POST", `{"backup_id":"bk1"}`, http.StatusForbidden},
		{"/api/v1/backups/bk2", "DELETE", "", http.StatusOK},
	} {
		if w := do(h, c.method, c.path, c.body, jsonHeader); w.Code != c.want {
			t.Errorf("%s %s = %d %s, want %d", c.method, c.path, w.Code, w.Body.String(), c.want)
		}
	}
	if repo.backups[0].view.Status != "present" {
		t.Errorf("the backup is %s after refused calls, want present", repo.backups[0].view.Status)
	}
}

func TestOnlyTheOwnerAndTheFormerOwnerReachTheArchiveOfADeletedProtectedServer(t *testing.T) {
	const drop, download, export = "/api/v1/backups/bk1", "/api/v1/backups/bk1/export", "/api/v1/servers/survival/backups/bk1/export"
	const restoreElsewhere, restoreSameName = "/api/v1/servers/other/restore-backup", "/api/v1/servers/survival/restore-backup"
	admin := &Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true}
	owner := &Principal{UserID: "u-owner", Role: "owner", ViaAdminAccess: true}
	former := &Principal{UserID: "u-srv-owner", Role: "user"}
	stranger := &Principal{UserID: "u-stranger", Role: "user"}
	for _, c := range []struct {
		name, method, path string
		as                 *Principal
		nameReused         bool
		want               int
	}{
		{"an admin deletes it", "DELETE", drop, admin, false, http.StatusNotFound},
		{"an admin restores it into another server", "POST", restoreElsewhere, admin, false, http.StatusForbidden},
		{"an admin deletes it once the name is reused", "DELETE", drop, admin, true, http.StatusNotFound},
		{"an admin downloads it", "POST", download, admin, false, http.StatusNotFound},
		{"an admin downloads it once the name is reused", "POST", download, admin, true, http.StatusNotFound},
		{"an admin downloads it from the server that reuses the name", "POST", export, admin, true, http.StatusNotFound},
		{"another player downloads it", "POST", download, stranger, false, http.StatusNotFound},
		{"the platform Owner downloads it", "POST", download, owner, false, http.StatusAccepted},
		{"the former owner downloads it", "POST", download, former, false, http.StatusAccepted},
		{"the former owner downloads it once the name is reused", "POST", download, former, true, http.StatusAccepted},
		{"an admin restores it into the server that reuses the name", "POST", restoreSameName, admin, true, http.StatusForbidden},
		{"the platform Owner restores it", "POST", restoreElsewhere, owner, false, http.StatusAccepted},
		{"the platform Owner deletes it", "DELETE", drop, owner, false, http.StatusOK},
		{"the former owner deletes it", "DELETE", drop, former, false, http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, repo, cl, ext := seedCollaboratorFixture(t, "Stopped", false)
			repo.backups[0].guarded = true
			repo.byName["other"] = &ServerRecord{Name: "other", OwnerID: "u-admin"}
			cl.byName["other"] = &ServerInfo{Name: "other", Phase: "Stopped", DesiredState: string(v1alpha1.DesiredStopped)}
			if c.nameReused {
				repo.byName["survival"] = &ServerRecord{Name: "survival", HeldSince: repo.backups[0].view.CreatedAt.Add(time.Hour)}
			} else {
				delete(repo.byName, "survival")
			}
			ext.set(c.as, nil)
			body := ""
			if c.path == restoreElsewhere || c.path == restoreSameName {
				body = `{"backup_id":"bk1"}`
			}
			w := do(a.ExternalHandler(), c.method, c.path, body, jsonHeader)
			if w.Code != c.want {
				t.Fatalf("%s %s = %d %s, want %d", c.method, c.path, w.Code, w.Body.String(), c.want)
			}
			if c.want >= http.StatusBadRequest && repo.backups[0].view.Status != "present" {
				t.Errorf("the archive is %s after a refused call, want present", repo.backups[0].view.Status)
			}
			if c.path != download || c.want != http.StatusAccepted {
				return
			}
			var export exportTicketView
			if err := json.Unmarshal(w.Body.Bytes(), &export); err != nil {
				t.Fatal(err)
			}
			status := "/api/v1/exports/" + export.Ticket
			if w := do(a.ExternalHandler(), "GET", status, "", nil); w.Code != http.StatusOK {
				t.Errorf("the download's status = %d %s, want 200", w.Code, w.Body.String())
			}
			ext.set(stranger, nil)
			if w := do(a.ExternalHandler(), "GET", status, "", nil); w.Code != http.StatusNotFound {
				t.Errorf("the download's status for another player = %d %s, want 404", w.Code, w.Body.String())
			}
		})
	}
}

// expireFails answers ExpireBackup with err after the lookup found the backup; ErrNotFound is a concurrent delete winning.
type expireFails struct {
	*fakeRepo
	err error
}

func (f expireFails) ExpireBackup(context.Context, string, time.Time) error { return f.err }
