//go:build pgint

package pgint

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivepolicy"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/reaper"
)

// reclaimCluster knows one server; the reaper skips every other row of the shared schema as one whose CRD is gone.
type reclaimCluster struct {
	name       string
	deletedPVC []string
}

func (c *reclaimCluster) Inspect(_ context.Context, name string) (reaper.ServerCRD, error) {
	if name != c.name {
		return reaper.ServerCRD{}, reaper.ErrNotFound
	}
	return reaper.ServerCRD{PVC: "world-" + name + "-0"}, nil
}

func (c *reclaimCluster) DeletePVC(_ context.Context, pvc string) error {
	c.deletedPVC = append(c.deletedPVC, pvc)
	return nil
}

func (c *reclaimCluster) HoldWorld(ctx context.Context, _ string) (context.Context, func(), error) {
	return ctx, func() {}, nil
}

func (c *reclaimCluster) WorldExists(context.Context, string) (bool, error) { return true, nil }

func (c *reclaimCluster) WorldVolumes(_ context.Context, server string) ([]string, error) {
	if server != c.name {
		return nil, errors.New("unexpected look at the volumes of " + server)
	}
	return []string{reaper.WorldPVCName(server)}, nil
}

func (c *reclaimCluster) OldCopies(context.Context, string, time.Duration) ([]string, time.Time, error) {
	return nil, time.Time{}, nil
}

func (c *reclaimCluster) ClearOwnerSettings(context.Context, string, string) error { return nil }

// DeleteServer is only reached by a retirement, which these tests do not ask for.
func (c *reclaimCluster) DeleteServer(_ context.Context, name, _ string) error {
	return errors.New("unexpected deletion of " + name)
}

type reclaimArchiver struct{ archived []string }

func (a *reclaimArchiver) Archive(_ context.Context, server, _ string) (backup.Archived, error) {
	ref := "/archives/" + server + "-new.tar.gz"
	a.archived = append(a.archived, ref)
	return backup.Archived{Ref: backup.ArchiveRef(ref), Size: 42}, nil
}

func (a *reclaimArchiver) Restore(context.Context, backup.ArchiveRef, string) error { return nil }
func (a *reclaimArchiver) Delete(context.Context, backup.ArchiveRef) error          { return nil }

func worldMark(t *testing.T, st *reaper.PGStore, server string) string {
	t.Helper()
	mark, err := st.WorldMark(context.Background(), server)
	if err != nil {
		t.Fatalf("WorldMark(%s): %v", server, err)
	}
	return mark
}

func TestReclaimRestartsReaperClock(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	name := "reclaim-" + suffix(t)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, 100, 128, 1)`,
		name); err != nil {
		t.Fatalf("seed server: %v", err)
	}
	first := newUser(t, "user", "reclaim-a")
	if ok, err := repo.ClaimServer(ctx, name, first.ID); err != nil || !ok {
		t.Fatalf("first claim = (%v, %v)", ok, err)
	}

	// The first owner went idle and the reaper took the world 20 days ago.
	reapedAt := time.Now().Add(-20 * reaper.Day)
	if _, err := db.ExecContext(ctx,
		`UPDATE servers SET last_active_at = $2, claimed_at = $3 WHERE name = $1`,
		name, reapedAt.Add(-16*reaper.Day), reapedAt.Add(-60*reaper.Day)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at, world_mark)
		 VALUES ($1, $2, $3, $4, 7, 'inactive_15d', 'present', $5, $6, $7)`,
		"bk-"+suffix(t), name, first.ID, "/archives/"+name+"-old.tar.gz", reapedAt, reapedAt.Add(90*reaper.Day), worldMark(t, st, name)); err != nil {
		t.Fatalf("seed the old archive: %v", err)
	}
	if err := st.ReleaseWorld(ctx, name, reapedAt, func(string) error { return nil }); err != nil {
		t.Fatalf("ReleaseWorld: %v", err)
	}
	// Leftover warning stamps must not survive into the next ownership.
	if _, err := db.ExecContext(ctx,
		`UPDATE servers SET warned_3d_at = $2, warned_1d_at = $2 WHERE name = $1`, name, reapedAt); err != nil {
		t.Fatal(err)
	}

	second := newUser(t, "user", "reclaim-b")
	before := time.Now()
	if ok, err := repo.ClaimServer(ctx, name, second.ID); err != nil || !ok {
		t.Fatalf("second claim = (%v, %v)", ok, err)
	}
	var lastActive time.Time
	var w3, w1 sql.NullTime
	if err := db.QueryRowContext(ctx,
		`SELECT last_active_at, warned_3d_at, warned_1d_at FROM servers WHERE name = $1`, name).Scan(&lastActive, &w3, &w1); err != nil {
		t.Fatal(err)
	}
	if lastActive.Before(before.Add(-time.Minute)) {
		t.Fatalf("last_active_at = %v after the claim at %v: the claim did not restart the clock", lastActive, before)
	}
	if w3.Valid || w1.Valid {
		t.Fatalf("warnings survived the claim: 3d=%v 1d=%v", w3, w1)
	}
	if f, ok, err := st.FreshBackup(ctx, name, worldMark(t, st, name)); err != nil || ok {
		t.Fatalf("FreshBackup = (%+v, %v, %v): the old archive counted as the new world's", f, ok, err)
	}

	cl := &reclaimCluster{name: name}
	ar := &reclaimArchiver{}
	now := time.Now()
	r := &reaper.Reaper{Cfg: reaper.DefaultConfig(), Store: st, Cluster: cl, Archiver: ar,
		Now: func() time.Time { return now }}
	if _, err := r.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if len(cl.deletedPVC) != 0 || len(ar.archived) != 0 {
		t.Fatalf("the reaper took a world claimed moments ago: deleted %v, archived %v", cl.deletedPVC, ar.archived)
	}

	// Idle for longer than allowed, it goes with a fresh archive once its removal was announced.
	start := now
	for day := time.Duration(16); day <= 21; day++ {
		now = start.Add(day * reaper.Day)
		if _, err := r.RunOnce(ctx); err != nil {
			t.Fatalf("RunOnce after %d days: %v", day, err)
		}
	}
	if len(ar.archived) != 1 || len(cl.deletedPVC) != 1 {
		t.Fatalf("after 21 idle days: archived %v, deleted %v; want one new archive, then the delete", ar.archived, cl.deletedPVC)
	}
	var owner sql.NullString
	var newest string
	if err := db.QueryRowContext(ctx, `SELECT owner_id FROM servers WHERE name = $1`, name).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx,
		`SELECT backup_ref FROM world_backups WHERE server_name = $1 ORDER BY created_at DESC LIMIT 1`, name).Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if owner.Valid || newest != ar.archived[0] {
		t.Fatalf("owner = %v, newest backup = %q; want released and %q", owner, newest, ar.archived[0])
	}
}

func TestIdleWorldAndBackupsSurviveTimeNobodyCouldUse(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	name, backupID := "notice-"+sfx, "bk-notice-"+sfx
	start := time.Now().Truncate(time.Second)
	owner := newUser(t, "user", "notice")
	seedOwnedServer(t, name, owner.ID, false)
	mustExec(t, `UPDATE servers SET last_active_at = $2, claimed_at = $2 WHERE name = $1`, name, start.Add(-40*reaper.Day))
	mustExec(t, `INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, 7, 'manual', 'present', $5, $6)`,
		backupID, name, owner.ID, "/archives/"+backupID+".tar.gz", start.Add(-20*reaper.Day), start.Add(10*reaper.Day+12*time.Hour))

	now, unsynced := start, false
	cl := &reclaimCluster{name: name}
	r := &reaper.Reaper{Cfg: reaper.DefaultConfig(), Store: reaper.NewPGStore(db), Cluster: cl, Archiver: &reclaimArchiver{},
		Now: func() time.Time { return now }, ClockUnsynced: func() bool { return unsynced }}
	for _, step := range []struct {
		day                   time.Duration
		teamMode, unsynced    bool
		worldGone, backupGone bool
		why                   string
	}{
		{day: 0, teamMode: true, why: "team mode keeps idle worlds"},
		{day: 1, why: "the switch to community mode only announces the removal"},
		{day: 3, why: "the notice period is still running"},
		{day: 33, unsynced: true, why: "the host was off for a month"},
		{day: 35, unsynced: true, why: "the clock has not been synchronized since the return"},
		{day: 36, why: "the hold ends, and the backup gets back the seven and a half days it had left at the last run before it"},
		{day: 38, why: "the new notice period is still running"},
		{day: 40, worldGone: true, why: "the notice period after the return is over"},
		{day: 42, worldGone: true, why: "the backup still has a day and a half left"},
		{day: 43, worldGone: true, why: "the backup still has half a day left"},
		{day: 44, worldGone: true, backupGone: true, why: "the retention the backup had left is over"},
	} {
		now, r.Cfg.KeepIdle, unsynced = start.Add(step.day*reaper.Day), step.teamMode, step.unsynced
		if _, err := r.RunOnce(ctx); err != nil {
			t.Fatalf("day %d: %v", step.day, err)
		}
		var status string
		if err := db.QueryRowContext(ctx, `SELECT status FROM world_backups WHERE id = $1`, backupID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if worldGone, backupGone := len(cl.deletedPVC) > 0, status != "present"; worldGone != step.worldGone || backupGone != step.backupGone {
			t.Fatalf("day %d (%s): world gone = %v, backup gone = %v; want %v and %v",
				step.day, step.why, worldGone, backupGone, step.worldGone, step.backupGone)
		}
	}
}

func TestFirstReaperRunAfterAClockJumpKeepsBackups(t *testing.T) {
	_, fresh := setupRepository(t)
	installed := time.Now()
	asOf, err := reaper.NewPGStore(fresh).BeginRun(context.Background(), installed.Add(200*reaper.Day), false)
	if err != nil {
		t.Fatalf("BeginRun: %v", err)
	}
	if asOf.After(installed.Add(reaper.Day)) {
		t.Fatalf("backups expire as of %s; want the day of the installation, %s", asOf, installed)
	}
}

func TestPlayerListEditOutdatesTheReaperArchive(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	for action, current := range map[string]bool{
		"access.kick": true, "access.whitelist.add": false, "access.whitelist.remove": false,
		"access.ban.ban": false, "access.ban.pardon": false,
		"access.permission.set": false, "access.group.add": false,
	} {
		t.Run(action, func(t *testing.T) {
			name, now := "lists-"+suffix(t), time.Now()
			if _, err := db.ExecContext(ctx, `INSERT INTO servers (name) VALUES ($1)`, name); err != nil {
				t.Fatalf("seed server: %v", err)
			}
			if err := st.InsertBackup(ctx, reaper.BackupRecord{
				ID: "bk-" + name, ServerName: name, BackupRef: "/archives/" + name + ".tar.gz", SizeBytes: 10,
				Reason: "released", TakenAt: now.Add(-time.Hour), ExpiresAt: now.Add(90 * reaper.Day), WorldMark: worldMark(t, st, name),
			}); err != nil {
				t.Fatalf("InsertBackup: %v", err)
			}
			if err := repo.Audit(ctx, api.AuditEntry{Actor: "pgint", Source: "external", Action: action, ServerName: name}); err != nil {
				t.Fatalf("Audit: %v", err)
			}
			if _, ok, err := st.FreshBackup(ctx, name, worldMark(t, st, name)); err != nil || ok != current {
				t.Fatalf("FreshBackup = (%v, %v); want %v", ok, err, current)
			}
		})
	}
}

func TestBackupReadBack(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	name := "readback-" + suffix(t)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, 100, 128, 1)`,
		name); err != nil {
		t.Fatalf("seed server: %v", err)
	}
	now := time.Now()
	sfx := suffix(t)
	older, newer := "bk-old-"+sfx, "bk-new-"+sfx
	mark := worldMark(t, st, name)
	for _, r := range []reaper.BackupRecord{
		{ID: older, ServerName: name, BackupRef: "/archives/" + older + ".tar.gz", SizeBytes: 10,
			Reason: "inactive_15d", ExpiresAt: now.Add(90 * reaper.Day), SHA256: "aa", SkippedEntries: 2, WorldMark: mark},
		{ID: newer, ServerName: name, BackupRef: "/archives/" + newer + ".tar.gz", SizeBytes: 10,
			Reason: "inactive_15d", ExpiresAt: now.Add(90 * reaper.Day), WorldMark: mark},
	} {
		if err := st.InsertBackup(ctx, r); err != nil {
			t.Fatalf("InsertBackup %s: %v", r.ID, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE world_backups SET created_at = CASE id WHEN $1 THEN $3::timestamptz ELSE $4::timestamptz END WHERE id IN ($1, $2)`,
		older, newer, now.Add(-2*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatalf("age backups: %v", err)
	}

	if f, ok, err := st.FreshBackup(ctx, name, mark); err != nil || !ok || f.ID != newer || f.SHA256 != "" {
		t.Fatalf("FreshBackup = (%+v, %v, %v); want %s with no digest yet", f, ok, err, newer)
	}

	// A read-back fills in a missing digest and never rewrites a recorded one.
	checked := now.Add(-time.Minute)
	for id, sum := range map[string]string{newer: "bb", older: "zz"} {
		if err := st.MarkBackupVerified(ctx, id, sum, checked); err != nil {
			t.Fatalf("MarkBackupVerified %s: %v", id, err)
		}
	}
	due := func(before time.Time) map[string]string {
		t.Helper()
		bs, err := st.BackupsToVerify(ctx, before, 100000)
		if err != nil {
			t.Fatalf("BackupsToVerify: %v", err)
		}
		out := map[string]string{}
		for _, b := range bs {
			if b.ServerName == name {
				out[b.ID] = b.SHA256
			}
		}
		return out
	}
	if got := due(checked.Add(-time.Second)); len(got) != 0 {
		t.Fatalf("due before their read-back = %v; want none", got)
	}
	if got := due(checked.Add(time.Second)); got[newer] != "bb" || got[older] != "aa" || len(got) != 2 {
		t.Fatalf("due after their read-back = %v; want %s=bb and %s=aa", got, newer, older)
	}

	corruptAt := now.Add(-30 * time.Second)
	if err := st.MarkBackupCorrupt(ctx, newer, corruptAt); err != nil {
		t.Fatalf("MarkBackupCorrupt: %v", err)
	}
	if err := st.MarkBackupCorrupt(ctx, newer, now); err != nil {
		t.Fatalf("MarkBackupCorrupt again: %v", err)
	}
	var first time.Time
	if err := db.QueryRowContext(ctx, `SELECT corrupt_at FROM world_backups WHERE id = $1`, newer).Scan(&first); err != nil ||
		!first.Equal(corruptAt.Truncate(time.Microsecond)) {
		t.Fatalf("corrupt_at = (%v, %v); want the first finding %v kept", first, err, corruptAt)
	}

	if err := repo.Audit(ctx, api.AuditEntry{Actor: "pgint", Source: "external", Action: "file.download", ServerName: name}); err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if f, ok, err := st.FreshBackup(ctx, name, worldMark(t, st, name)); err != nil || !ok || f.ID != older || f.SHA256 != "aa" {
		t.Fatalf("FreshBackup after corruption = (%+v, %v, %v); want the intact %s", f, ok, err, older)
	}
	if err := repo.Audit(ctx, api.AuditEntry{Actor: "pgint", Source: "external", Action: "file.write", ServerName: name + ":world/level.dat"}); err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if f, ok, err := st.FreshBackup(ctx, name, worldMark(t, st, name)); err != nil || ok {
		t.Fatalf("FreshBackup = (%+v, %v, %v): an archive older than a file edit counted as the current world", f, ok, err)
	}
	if got := due(now.Add(reaper.Day)); len(got) != 1 || got[older] == "" {
		t.Fatalf("due after corruption = %v; want only %s", got, older)
	}
	if b, err := repo.LatestBackup(ctx, name); err != nil || b.ID != older {
		t.Fatalf("LatestBackup = (%+v, %v); want %s", b, err, older)
	}
	if b, err := repo.BackupByID(ctx, newer); err != nil || !b.Corrupt {
		t.Fatalf("BackupByID(corrupt) = (%+v, %v); want Corrupt", b, err)
	}
	if b, err := repo.BackupByID(ctx, older); err != nil || b.Corrupt || b.SHA256 != "aa" {
		t.Fatalf("BackupByID(intact) = (%+v, %v); want not Corrupt, sha256 aa", b, err)
	}

	views, _, err := repo.AllBackups(ctx, api.BackupListOpts{Server: name, Limit: api.MaxBackupListLimit})
	if err != nil {
		t.Fatalf("AllBackups: %v", err)
	}
	seen := 0
	for _, v := range views {
		switch v.ID {
		case newer:
			seen++
			if !v.Corrupt || v.VerifiedAt == nil || v.SkippedEntries != 0 {
				t.Fatalf("listed corrupt backup = %+v; want corrupt, verified_at set", v)
			}
		case older:
			seen++
			if v.Corrupt || v.VerifiedAt == nil || v.SkippedEntries != 2 {
				t.Fatalf("listed intact backup = %+v; want verified_at set and 2 skipped entries", v)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("AllBackups listed %d of the 2 backups", seen)
	}

	if excess, err := st.ExcessBackups(ctx, name, "", "inactive_15d", 1, ""); err != nil || len(excess) != 1 || excess[0].ID != newer {
		t.Fatalf("ExcessBackups(keep 1) = (%+v, %v); want the corrupt %s pruned first", excess, err, newer)
	}

	live := func() map[string]bool {
		t.Helper()
		refs, err := st.LiveBackupRefs(ctx)
		if err != nil {
			t.Fatalf("LiveBackupRefs: %v", err)
		}
		out := map[string]bool{}
		for _, r := range refs {
			out[r] = true
		}
		return out
	}
	if l := live(); !l["/archives/"+older+".tar.gz"] || !l["/archives/"+newer+".tar.gz"] {
		t.Fatalf("live refs miss a present backup")
	}
	if deleted, err := st.DeleteBackup(ctx, newer, now, func() error { return nil }); err != nil || !deleted {
		t.Fatalf("DeleteBackup = (%v, %v), want it deleted", deleted, err)
	}
	if l := live(); l["/archives/"+newer+".tar.gz"] || !l["/archives/"+older+".tar.gz"] {
		t.Fatalf("live refs after deleting %s still claim its archive", newer)
	}
}

type stubOpsAuth struct{}

func (stubOpsAuth) Authenticate(*http.Request) (api.Caller, error) { return api.CallerOps, nil }

type stubRestoreCluster struct {
	api.Cluster
	ensured []string
}

func (c *stubRestoreCluster) GetServer(_ context.Context, name string) (*api.ServerInfo, error) {
	return &api.ServerInfo{Name: name, Phase: "Stopped", DesiredState: string(v1alpha1.DesiredStopped)}, nil
}

func (c *stubRestoreCluster) EnsureWorldVolume(_ context.Context, name string) error {
	c.ensured = append(c.ensured, name)
	return nil
}

func (c *stubRestoreCluster) AcquireMaintenance(context.Context, string, string) (string, error) {
	return "", nil
}

func (c *stubRestoreCluster) ReleaseMaintenance(context.Context, string, string) error { return nil }

type stubRestorer struct{ refs []string }

func (r *stubRestorer) Restore(_ context.Context, _, ref, _ string) error {
	r.refs = append(r.refs, ref)
	return nil
}

func TestInternalRestoreScopesBackupsToCurrentOwner(t *testing.T) {
	ctx := context.Background()
	name := "rebuild-" + suffix(t)
	userA := newUser(t, "user", "rebuild-a")
	userB := newUser(t, "user", "rebuild-b")
	seedOwnedServer(t, name, userB.ID, false)

	now := time.Now().UTC().Truncate(time.Microsecond)
	seedBackup := func(id string, owner any, ref string, created time.Time) {
		t.Helper()
		if _, err := db.ExecContext(ctx,
			`INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at)
			 VALUES ($1, $2, $3, $4, 64, 'inactive_15d', 'present', $5, $6)`,
			id, name, owner, ref, created, created.Add(90*reaper.Day)); err != nil {
			t.Fatalf("seed backup %s: %v", id, err)
		}
	}
	seedBackup("bk-a-"+suffix(t), userA.ID, "/archives/"+name+"-a.tar.gz", now)

	cl := &stubRestoreCluster{}
	restorer := &stubRestorer{}
	h := (&api.API{Repo: repo, Cluster: cl, Internal: stubOpsAuth{}, Restorer: restorer}).InternalHandler()
	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/internal/servers/"+name+"/restore", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	if w := call(); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"no_backup"`) || len(restorer.refs) != 0 || len(cl.ensured) != 0 {
		t.Fatalf("with only former owner's backup = %d %s, refs=%v, ensured=%v; want 404 no_backup", w.Code, w.Body.String(), restorer.refs, cl.ensured)
	}

	refB := "/archives/" + name + "-b.tar.gz"
	seedBackup("bk-b-"+suffix(t), userB.ID, refB, now.Add(-time.Hour))
	if w := call(); w.Code != http.StatusAccepted || len(restorer.refs) != 1 || restorer.refs[0] != refB {
		t.Fatalf("with current owner's older backup = %d %s, refs=%v; want 202 and %s", w.Code, w.Body.String(), restorer.refs, refB)
	}

	restorer.refs, cl.ensured = nil, nil
	if err := reaper.NewPGStore(db).ReleaseWorld(ctx, name, now, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if w := call(); w.Code != http.StatusNotFound || len(restorer.refs) != 0 {
		t.Fatalf("unclaimed server with tenant backups = %d %s, refs=%v; want 404 no_backup", w.Code, w.Body.String(), restorer.refs)
	}

	refUnclaimed := "/archives/" + name + "-unclaimed.tar.gz"
	seedBackup("bk-u-"+suffix(t), nil, refUnclaimed, now.Add(-2*time.Hour))
	if w := call(); w.Code != http.StatusAccepted || len(restorer.refs) != 1 || restorer.refs[0] != refUnclaimed {
		t.Fatalf("unclaimed server with unclaimed backup = %d %s, refs=%v; want 202 and %s", w.Code, w.Body.String(), restorer.refs, refUnclaimed)
	}
}

func TestLongerRetentionKeepsExistingBackupsLonger(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	created := time.Now().UTC().Truncate(time.Second).Add(-24 * time.Hour)
	seed := func(id, reason string, keep time.Duration) {
		t.Helper()
		if _, err := db.ExecContext(ctx,
			`INSERT INTO world_backups (id, server_name, backup_ref, size_bytes, reason, status, created_at, expires_at)
			 VALUES ($1, $2, $3, 1, $4, 'present', $5, $6)`,
			id, "keep-"+sfx, "/archives/"+id+".tar.gz", reason, created, created.Add(keep)); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	released, manual := "bk-rel-"+sfx, "bk-man-"+sfx
	seed(released, reaper.ReasonReleased, 30*reaper.Day)
	seed(manual, "manual", 30*reaper.Day)
	const forgetPolicy = `DELETE FROM platform_settings WHERE key = $1`
	mustExec(t, forgetPolicy, archivepolicy.Key)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM world_backups WHERE id IN ($1, $2)`, released, manual)
		_, _ = db.ExecContext(context.Background(), forgetPolicy, archivepolicy.Key)
	})

	change := api.SettingChange{Key: archivepolicy.Key, Value: []byte("null")}
	if err := repo.SetArchivePolicy(ctx, change, map[string]time.Duration{
		reaper.ReasonReleased: 365 * reaper.Day,
		"manual":              7 * reaper.Day,
	}); err != nil {
		t.Fatalf("SetArchivePolicy: %v", err)
	}
	if err := repo.SetArchivePolicy(ctx, change, map[string]time.Duration{
		reaper.ReasonReleased: 730 * reaper.Day,
	}); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("SetArchivePolicy after another change = %v, want ErrConflict", err)
	}
	expiry := func(id string) time.Time {
		t.Helper()
		var at time.Time
		if err := db.QueryRowContext(ctx, `SELECT expires_at FROM world_backups WHERE id = $1`, id).Scan(&at); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		return at.UTC()
	}
	if got, want := expiry(released), created.Add(365*reaper.Day); !got.Equal(want) {
		t.Fatalf("released archive expires %s, want %s: the accepted change alone counts", got, want)
	}
	if got, want := expiry(manual), created.Add(30*reaper.Day); !got.Equal(want) {
		t.Fatalf("manual backup expires %s, want %s: shorter retention must not cut a kept backup short", got, want)
	}
}

func TestBackupEvictionPrefersHeaviestOwner(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	sfx := suffix(t)
	heavy := newUser(t, "user", "evict-heavy")
	light := newUser(t, "user", "evict-light")
	srvHeavy := "evict-h-" + sfx
	srvLight := "evict-l-" + sfx
	seedOwnedServer(t, srvHeavy, heavy.ID, false)
	seedOwnedServer(t, srvLight, light.ID, false)

	baseBytes, err := st.PresentBackupBytes(ctx)
	if err != nil {
		t.Fatalf("PresentBackupBytes: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	seed := func(id, srv, owner string, size int64, created time.Time) {
		t.Helper()
		if _, err := db.ExecContext(ctx,
			`INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at)
			 VALUES ($1, $2, $3, $4, $5, 'manual', 'present', $6, $7)`,
			id, srv, owner, "/archives/"+id+".tar.gz", size, created, created.Add(30*reaper.Day)); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	victimID := "bk-light-" + sfx
	heavyOldID := "bk-heavy1-" + sfx
	heavyNewID := "bk-heavy2-" + sfx
	heavySize := baseBytes + 4000
	seed(victimID, srvLight, light.ID, 100, now.Add(-10*time.Hour))
	seed(heavyOldID, srvHeavy, heavy.ID, heavySize, now.Add(-2*time.Hour))
	seed(heavyNewID, srvHeavy, heavy.ID, heavySize, now.Add(-time.Hour))
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM world_backups WHERE id IN ($1, $2, $3)`, victimID, heavyOldID, heavyNewID)
	})

	heavyUsed, owners, err := repo.OwnerBackupStoreBytes(ctx, heavy.ID)
	if err != nil || heavyUsed != 2*heavySize || owners < 2 {
		t.Fatalf("OwnerBackupStoreBytes(heavy) = (%d, %d, %v); want (%d, >=2, nil)", heavyUsed, owners, err, 2*heavySize)
	}
	lightUsed, _, err := repo.OwnerBackupStoreBytes(ctx, light.ID)
	if err != nil || lightUsed != 100 {
		t.Fatalf("OwnerBackupStoreBytes(light) = (%d, %v); want (100, nil)", lightUsed, err)
	}

	evictable, err := st.EvictableBackups(ctx)
	if err != nil {
		t.Fatalf("EvictableBackups: %v", err)
	}
	var order []string
	for _, b := range evictable {
		if b.ServerName == srvHeavy || b.ServerName == srvLight {
			order = append(order, b.ID)
		}
	}
	want := []string{heavyOldID, heavyNewID, victimID}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("eviction order = %v, want %v", order, want)
	}

	if _, err := db.ExecContext(ctx, `UPDATE servers SET last_active_at = $2, idle_notice_at = $3 WHERE name = $1`,
		srvHeavy, now.Add(-20*reaper.Day), now.Add(-5*reaper.Day)); err != nil {
		t.Fatalf("age %s: %v", srvHeavy, err)
	}
	cfg := reaper.DefaultConfig()
	cfg.MaxLocalBytes = baseBytes + heavySize + 500
	cl := &reclaimCluster{name: srvHeavy}
	ar := &reclaimArchiver{}
	r := &reaper.Reaper{Cfg: cfg, Store: st, Cluster: cl, Archiver: ar, Now: func() time.Time { return now }}
	if _, err := r.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	statusOf := func(id string) string {
		t.Helper()
		var s string
		if err := db.QueryRowContext(ctx, `SELECT status FROM world_backups WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatalf("status %s: %v", id, err)
		}
		return s
	}
	if got := statusOf(heavyOldID); got != "deleted" {
		t.Fatalf("%s status = %q, want deleted", heavyOldID, got)
	}
	if got := statusOf(victimID); got != "present" {
		t.Fatalf("%s status = %q, want present", victimID, got)
	}
}
