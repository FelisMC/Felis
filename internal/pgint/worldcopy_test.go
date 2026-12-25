//go:build pgint

package pgint

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/reaper"
)

func seedWorldCopy(t *testing.T, id, server, owner, reason string, created, expires time.Time) {
	t.Helper()
	mustExec(t, `INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, 1, $5, 'present', $6, $7)`, id, server, owner, "/archives/"+id+".tar.gz", reason, created, expires)
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), `DELETE FROM world_backups WHERE id = $1`, id) })
}

func TestLatestWorldCopyFollowsARestore(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "user", "copy")
	name := "copy-" + sfx
	seedOwnedServer(t, name, owner.ID, false)

	now := mustNow()
	expires := now.Add(30 * reaper.Day)
	wanted, griefed, played := "bk-wanted-"+sfx, "bk-griefed-"+sfx, "bk-played-"+sfx
	seedWorldCopy(t, wanted, name, owner.ID, "manual", now.Add(-48*time.Hour), expires)
	seedWorldCopy(t, griefed, name, owner.ID, "scheduled", now.Add(-time.Hour), expires)

	latest := func(want, when string) {
		t.Helper()
		if b, err := repo.LatestWorldCopy(ctx, name); err != nil || b.ID != want {
			t.Fatalf("LatestWorldCopy %s = (%+v, %v), want %s", when, b, err, want)
		}
	}
	record := func(id string, at time.Time) {
		t.Helper()
		if err := repo.RecordRestore(ctx, name, "/archives/"+id+".tar.gz", at); err != nil {
			t.Fatalf("RecordRestore: %v", err)
		}
	}
	latest(griefed, "before the restore")
	record(wanted, now.Add(10*time.Minute))
	record(griefed, now.Add(5*time.Minute))
	latest(wanted, "after restoring the older backup")

	mustExec(t, `UPDATE world_backups SET status = 'deleted' WHERE id = $1`, wanted)
	if b, err := repo.LatestWorldCopy(ctx, name); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("LatestWorldCopy with only a copy of the replaced world = (%+v, %v), want ErrNotFound", b, err)
	}
	mustExec(t, `UPDATE world_backups SET status = 'present' WHERE id = $1`, wanted)
	seedWorldCopy(t, played, name, owner.ID, "replica", now.Add(time.Hour), expires)
	latest(played, "after a copy of the restored world")
}

func TestWorldChangedAtCountsOnlyTheCurrentOwnersChanges(t *testing.T) {
	ctx := context.Background()
	owner := newUser(t, "user", "changed")
	name := "changed-" + suffix(t)
	seedOwnedServer(t, name, owner.ID, false)
	claimed := mustNow().Add(-2 * time.Hour)
	mustExec(t, `UPDATE servers SET claimed_at = $2, last_active_at = $3 WHERE name = $1`, name, claimed, claimed.Add(-time.Hour))

	if at, err := repo.WorldChangedAt(ctx, name); err != nil || !at.IsZero() {
		t.Fatalf("WorldChangedAt with play only before the claim = (%v, %v), want zero", at, err)
	}
	if err := repo.Audit(ctx, api.AuditEntry{Actor: "pgint", Source: "external", Action: "file.write", ServerName: name + ":world/level.dat"}); err != nil {
		t.Fatal(err)
	}
	if at, err := repo.WorldChangedAt(ctx, name); err != nil || !at.After(claimed) {
		t.Fatalf("WorldChangedAt after a file edit = (%v, %v), want a time after the claim", at, err)
	}
}

func TestRetentionSparesTheBackupAWorldWasRestoredFrom(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	sfx := suffix(t)
	owner := newUser(t, "user", "source")
	name := "source-" + sfx
	seedOwnedServer(t, name, owner.ID, false)

	now := mustNow()
	source, replaced := "bk-source-"+sfx, "bk-replaced-"+sfx
	seedWorldCopy(t, source, name, owner.ID, "manual", now.Add(-3*time.Hour), now.Add(-time.Minute))
	seedWorldCopy(t, replaced, name, owner.ID, "manual", now.Add(-2*time.Hour), now.Add(-time.Minute))
	if err := repo.RecordRestore(ctx, name, "/archives/"+source+".tar.gz", now.Add(time.Minute)); err != nil {
		t.Fatalf("RecordRestore: %v", err)
	}

	offered := func() map[string]bool {
		t.Helper()
		ids := map[string]bool{}
		for _, list := range []func() ([]reaper.StoredBackup, error){
			func() ([]reaper.StoredBackup, error) { return st.ListExpiredBackups(ctx, now) },
			func() ([]reaper.StoredBackup, error) { return st.ExcessBackups(ctx, name, owner.ID, "manual", 0, "") },
			func() ([]reaper.StoredBackup, error) { return st.EvictableBackups(ctx) },
		} {
			rows, err := list()
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range rows {
				ids[b.ID] = true
			}
		}
		return ids
	}
	if ids := offered(); ids[source] || !ids[replaced] {
		t.Fatalf("up for removal: source %v, replaced copy %v; want only the replaced copy", ids[source], ids[replaced])
	}
	seedWorldCopy(t, "bk-newer-"+sfx, name, owner.ID, "manual", now.Add(time.Hour), now.Add(reaper.Day))
	if !offered()[source] {
		t.Fatal("the restored backup is kept although a newer copy exists")
	}
}

func TestArchiveStaysReachableWhenItsOwnerReclaimsTheName(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "user", "again")
	name := "again-" + sfx
	seedOwnedServer(t, name, owner.ID, false)

	now := mustNow()
	expires := now.Add(30 * reaper.Day)
	archive, current := "bk-former-"+sfx, "bk-present-"+sfx
	seedWorldCopy(t, archive, name, owner.ID, "released", now.Add(-time.Hour), expires)
	if err := reaper.NewPGStore(db).ReleaseWorld(ctx, name, now, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.ClaimServer(ctx, name, owner.ID); err != nil || !ok {
		t.Fatalf("reclaim = %v, %v", ok, err)
	}
	seedWorldCopy(t, current, name, owner.ID, "manual", now.Add(time.Hour), expires)

	list, _, err := repo.BackupsForUser(ctx, owner.ID, api.BackupListOpts{Server: name, Detached: true, Limit: 10})
	if err != nil || len(list) != 1 || list[0].ID != archive {
		t.Fatalf("archives after the reclaim = %+v, %v; want only %s", list, err, archive)
	}
}

func TestRetentionSparesABackupARestoreStillNeeds(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	sfx := suffix(t)
	owner := newUser(t, "user", "hold")
	name := "hold-" + sfx
	seedOwnedServer(t, name, owner.ID, false)

	now := mustNow()
	held, free, newest := "bk-held-"+sfx, "bk-free-"+sfx, "bk-new-"+sfx
	seedWorldCopy(t, held, name, owner.ID, "manual", now.Add(-3*time.Hour), now.Add(-time.Minute))
	seedWorldCopy(t, free, name, owner.ID, "manual", now.Add(-2*time.Hour), now.Add(-time.Minute))
	seedWorldCopy(t, newest, name, owner.ID, "manual", now.Add(-time.Hour), now.Add(time.Hour))
	if err := repo.HoldBackup(ctx, held, now.Add(time.Hour)); err != nil {
		t.Fatalf("HoldBackup: %v", err)
	}

	mine := func(rows []reaper.StoredBackup, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, b := range rows {
			if b.ServerName == name {
				ids = append(ids, b.ID)
			}
		}
		return ids
	}
	if got := mine(st.ExcessBackups(ctx, name, owner.ID, "manual", 1, "")); !slices.Equal(got, []string{free}) {
		t.Fatalf("backups past the keep count = %v, want only %s", got, free)
	}
	if got := mine(st.ListExpiredBackups(ctx, now)); !slices.Equal(got, []string{free}) {
		t.Fatalf("expired backups = %v, want only %s", got, free)
	}
	if slices.Contains(mine(st.EvictableBackups(ctx)), held) {
		t.Fatalf("%s is up for eviction while a restore needs it", held)
	}
	mustExec(t, `UPDATE world_backups SET held_until = now() - interval '1 minute' WHERE id = $1`, held)
	if got := mine(st.ExcessBackups(ctx, name, owner.ID, "manual", 1, "")); !slices.Equal(got, []string{held, free}) {
		t.Fatalf("backups past the keep count once the hold ended = %v, want %s and %s", got, held, free)
	}
}

func TestABackupIsEitherHeldOrDeleted(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	sfx := suffix(t)
	owner := newUser(t, "user", "either")
	name := "either-" + sfx
	seedOwnedServer(t, name, owner.ID, false)

	now := mustNow()
	id := "bk-either-" + sfx
	seedWorldCopy(t, id, name, owner.ID, "manual", now.Add(-time.Hour), now.Add(-time.Minute))
	if err := repo.HoldBackup(ctx, id, now.Add(time.Hour)); err != nil {
		t.Fatalf("HoldBackup: %v", err)
	}
	deleted, err := st.DeleteBackup(ctx, id, now, func() error {
		t.Error("the archive of a held backup was removed")
		return nil
	})
	if err != nil || deleted {
		t.Fatalf("DeleteBackup of a held backup = (%v, %v), want it refused", deleted, err)
	}

	mustExec(t, `UPDATE world_backups SET held_until = NULL WHERE id = $1`, id)
	deleted, err = st.DeleteBackup(ctx, id, now, func() error {
		hold, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		if err := repo.HoldBackup(hold, id, now.Add(time.Hour)); err == nil {
			t.Error("a restore held the backup while its archive was removed")
		}
		return nil
	})
	if err != nil || !deleted {
		t.Fatalf("DeleteBackup of a free backup = (%v, %v), want it deleted", deleted, err)
	}
}

func TestNewestReplicaOutlivesItsRetention(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	sfx := suffix(t)
	owner := newUser(t, "user", "replica")
	name := "replica-" + sfx
	seedOwnedServer(t, name, owner.ID, false)

	now := mustNow()
	older, newest := "bk-older-"+sfx, "bk-newest-"+sfx
	seedWorldCopy(t, older, name, owner.ID, "replica", now.Add(-5*reaper.Day), now.Add(-3*reaper.Day))
	seedWorldCopy(t, newest, name, owner.ID, "replica", now.Add(-4*reaper.Day), now.Add(-2*reaper.Day))

	expired := func() []string {
		t.Helper()
		rows, err := st.ListExpiredBackups(ctx, now)
		if err != nil {
			t.Fatalf("ListExpiredBackups: %v", err)
		}
		var ids []string
		for _, b := range rows {
			if b.ServerName == name {
				ids = append(ids, b.ID)
			}
		}
		return ids
	}
	if got := expired(); !slices.Equal(got, []string{older}) {
		t.Fatalf("expired copies = %v, want only %s: the last copy of an existing world must stay", got, older)
	}
	seedWorldCopy(t, "bk-daily-"+sfx, name, owner.ID, "scheduled", now.Add(-time.Hour), now.Add(7*reaper.Day))
	if got := expired(); !slices.Equal(got, []string{older, newest}) {
		t.Fatalf("expired copies = %v, want both replicas once a newer backup exists", got)
	}
}
