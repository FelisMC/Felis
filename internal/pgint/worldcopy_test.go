//go:build pgint

package pgint

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/reaper"
	"felis.lolicon.best/internal/store"
)

func seedWorldCopy(t *testing.T, id, server, owner, reason string, created, expires time.Time) {
	t.Helper()
	mustExec(t, `INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at)
		VALUES ($1, $2, NULLIF($3, ''), $4, 1, $5, 'present', $6, $7)`, id, server, owner, "/archives/"+id+".tar.gz", reason, created, expires)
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

func TestABackupRecordedAfterARestoreStillShowsTheReplacedWorld(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "user", "late")
	name := "late-" + sfx
	seedOwnedServer(t, name, owner.ID, false)
	now := mustNow()
	mustExec(t, `UPDATE servers SET created_at = $2 WHERE name = $1`, name, now.Add(-48*time.Hour))
	expires := now.Add(30 * reaper.Day)
	wanted := "bk-wanted-" + sfx
	seedWorldCopy(t, wanted, name, owner.ID, "manual", now.Add(-24*time.Hour), expires)
	if err := repo.RecordRestore(ctx, name, "/archives/"+wanted+".tar.gz", now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	seedWorldCopy(t, "bk-live-"+sfx, name, owner.ID, "scheduled", now.Add(-30*time.Minute), expires)
	if b, err := repo.LatestWorldCopy(ctx, name); err != nil || b.ID != wanted {
		t.Fatalf("LatestWorldCopy = (%+v, %v), want %s", b, err, wanted)
	}
}

func TestABackupMadeBeforeItsRestoreWasRecordedIsTheNewest(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "user", "soon")
	name := "soon-" + sfx
	seedOwnedServer(t, name, owner.ID, false)
	now := mustNow()
	mustExec(t, `UPDATE servers SET created_at = $2 WHERE name = $1`, name, now.Add(-48*time.Hour))
	expires := now.Add(30 * reaper.Day)
	wanted, played := "bk-wanted-"+sfx, "bk-played-"+sfx
	seedWorldCopy(t, wanted, name, owner.ID, "manual", now.Add(-24*time.Hour), expires)
	seedWorldCopy(t, "bk-griefed-"+sfx, name, owner.ID, "scheduled", now.Add(-time.Hour), expires)
	seedWorldCopy(t, played, name, owner.ID, "manual", now.Add(-time.Minute), expires)
	if err := repo.RecordRestore(ctx, name, "/archives/"+wanted+".tar.gz", now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if b, err := repo.LatestWorldCopy(ctx, name); err != nil || b.ID != played {
		t.Fatalf("LatestWorldCopy = (%+v, %v), want %s", b, err, played)
	}
}

func TestARestoreCountsAfterTheClockWasCorrected(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "user", "ahead")
	name := "ahead-" + sfx
	seedOwnedServer(t, name, owner.ID, false)
	now := mustNow()
	mustExec(t, `UPDATE servers SET claimed_at = $2 WHERE name = $1`, name, now.Add(30*reaper.Day))
	expires := now.Add(60 * reaper.Day)
	source := "bk-source-" + sfx
	seedWorldCopy(t, source, name, owner.ID, "manual", now.Add(-2*time.Hour), expires)
	seedWorldCopy(t, "bk-replaced-"+sfx, name, owner.ID, "manual", now.Add(-time.Hour), expires)
	if err := repo.RecordRestore(ctx, name, "/archives/"+source+".tar.gz", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if b, err := repo.LatestWorldCopy(ctx, name); err != nil || b.ID != source {
		t.Fatalf("LatestWorldCopy = (%+v, %v), want %s", b, err, source)
	}
}

func TestAReleasedServerForgetsItsFormerOwnersRestore(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "user", "leaves")
	name := "leaves-" + sfx
	seedOwnedServer(t, name, owner.ID, false)
	now := mustNow()
	mustExec(t, `UPDATE servers SET created_at = $2 WHERE name = $1`, name, now.Add(-48*time.Hour))
	source := "bk-source-" + sfx
	seedWorldCopy(t, source, name, owner.ID, "manual", now.Add(-24*time.Hour), now.Add(30*reaper.Day))
	if err := reaper.NewPGStore(db).ReleaseWorld(ctx, name, now, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		when string
		at   time.Time
		want string
	}{
		{"before the release", now.Add(-10 * time.Minute), ""},
		{"after the release", now.Add(time.Minute), source},
	} {
		if err := repo.RecordRestore(ctx, name, "/archives/"+source+".tar.gz", tc.at); err != nil {
			t.Fatal(err)
		}
		var got string
		b, err := repo.LatestWorldCopy(ctx, name)
		if err == nil {
			got = b.ID
		} else if !errors.Is(err, api.ErrNotFound) {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("LatestWorldCopy with a restore %s = %q, want %q", tc.when, got, tc.want)
		}
	}
}

func TestUsedSinceTellsPeopleFromTheRebuild(t *testing.T) {
	ctx := context.Background()
	owner, next := newUser(t, "user", "rebuilt"), newUser(t, "user", "next")
	firstRunEnded := mustNow().Add(-time.Hour)
	restoredBy := func(actor string) func(string) error {
		return func(name string) error {
			return repo.Audit(ctx, api.AuditEntry{Actor: actor, Source: "pgint", Action: "backup.restore", ServerName: name})
		}
	}
	for _, tc := range []struct {
		what string
		do   func(name string) error
		want bool
	}{
		{"nothing", func(string) error { return nil }, false},
		{"a restore by the rebuild", restoredBy("restore-host"), false},
		{"a restore by hand", restoredBy("admin"), true},
		{"a player", func(name string) error { return repo.RecordActivity(ctx, []string{name}) }, true},
		{"a new owner", func(name string) error {
			_, _, err := repo.AssignServer(ctx, name, next.ID, nil, api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}, true)
			return err
		}, true},
	} {
		t.Run(tc.what, func(t *testing.T) {
			name := "used-" + suffix(t)
			seedOwnedServer(t, name, owner.ID, false)
			mustExec(t, `UPDATE servers SET last_active_at = $2 WHERE name = $1`, name, firstRunEnded.Add(-time.Hour))
			if err := tc.do(name); err != nil {
				t.Fatal(err)
			}
			if got, err := repo.UsedSince(ctx, name, firstRunEnded); err != nil || got != tc.want {
				t.Errorf("UsedSince = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestAnAssignedWorldKeepsItsNewestBackup(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	from, to := newUser(t, "user", "gave"), newUser(t, "user", "got")
	name := "gave-" + sfx
	seedOwnedServer(t, name, from.ID, false)
	now := mustNow()
	expires := now.Add(30 * reaper.Day)
	inherited, own := "bk-inherited-"+sfx, "bk-own-"+sfx
	seedWorldCopy(t, "bk-older-"+sfx, name, from.ID, "scheduled", now.Add(-2*time.Hour), expires)
	seedWorldCopy(t, inherited, name, from.ID, "scheduled", now.Add(-time.Hour), expires)
	if _, _, err := repo.AssignServer(ctx, name, to.ID, nil, api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}, true); err != nil {
		t.Fatal(err)
	}

	if b, err := repo.LatestWorldCopy(ctx, name); err != nil || b.ID != inherited {
		t.Fatalf("LatestWorldCopy after the assignment = (%+v, %v), want %s", b, err, inherited)
	}
	if list, _, err := repo.BackupsForUser(ctx, to.ID, api.BackupListOpts{Server: name, Limit: 10}); err != nil || len(list) != 0 {
		t.Fatalf("the new owner sees %+v, %v; want none of the former owner's backups", list, err)
	}
	seedWorldCopy(t, own, name, to.ID, "scheduled", now.Add(time.Hour), expires)
	if b, err := repo.LatestWorldCopy(ctx, name); err != nil || b.ID != own {
		t.Fatalf("LatestWorldCopy after the new owner's first backup = (%+v, %v), want %s", b, err, own)
	}
}

func TestAClaimKeepsABackupOnlyOfTheWorldStillOnTheVolume(t *testing.T) {
	ctx := context.Background()
	claimer := newUser(t, "user", "claims")
	for _, tc := range []struct {
		name, owner       string
		emptied, released bool
	}{
		{name: "a world without an owner"},
		{name: "a world without an owner that was emptied before its release was recorded", emptied: true},
		{name: "a world without an owner that was archived and emptied", emptied: true, released: true},
		{name: "the claimer's own former world", owner: claimer.ID, emptied: true, released: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sfx := suffix(t)
			name, world := "claims-"+sfx, "bk-world-"+sfx
			mustExec(t, `INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb, owner_id)
				VALUES ($1, 100, 128, 1, NULLIF($2, ''))`, name, tc.owner)
			now := mustNow()
			expires := now.Add(30 * reaper.Day)
			seedWorldCopy(t, world, name, tc.owner, "manual", now.Add(-2*time.Hour), expires)
			if tc.emptied {
				seedWorldCopy(t, "bk-archive-"+sfx, name, tc.owner, "released", now.Add(-time.Hour), expires)
			}
			if tc.released {
				if err := reaper.NewPGStore(db).ReleaseWorld(ctx, name, now, func(string) error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if ok, err := repo.ClaimServer(ctx, name, claimer.ID); err != nil || !ok {
				t.Fatalf("claim = %v, %v", ok, err)
			}
			b, err := repo.LatestWorldCopy(ctx, name)
			if tc.emptied && !errors.Is(err, api.ErrNotFound) {
				t.Fatalf("LatestWorldCopy of an emptied server = (%+v, %v), want ErrNotFound", b, err)
			}
			if !tc.emptied && (err != nil || b.ID != world) {
				t.Fatalf("LatestWorldCopy = (%+v, %v), want %s", b, err, world)
			}
		})
	}
}

func TestARecreatedServerHasNoneOfTheFormerServersBackups(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	name := "reused-" + sfx
	manager := newUser(t, "user", "manages")
	now := mustNow()
	expires := now.Add(30 * reaper.Day)
	current := "bk-current-" + sfx
	if err := repo.SeedServer(ctx, name, name, 100, 128, 1); err != nil {
		t.Fatal(err)
	}
	seedWorldCopy(t, "bk-former-"+sfx, name, "", "released", now.Add(-time.Hour), expires)
	mustExec(t, `UPDATE servers SET deleted_at = now() WHERE name = $1`, name)
	if err := repo.SeedServer(ctx, name, name, 100, 128, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertServerCollaborator(ctx, name, "", manager.ID, api.CollabRoleManager, manager.ID); err != nil {
		t.Fatal(err)
	}

	if b, err := repo.LatestWorldCopy(ctx, name); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("LatestWorldCopy of the new server = (%+v, %v), want ErrNotFound", b, err)
	}
	seedWorldCopy(t, current, name, "", "manual", now.Add(time.Hour), expires)
	list, _, err := repo.BackupsForUser(ctx, manager.ID, api.BackupListOpts{Server: name, Limit: 10})
	if err != nil || len(list) != 1 || list[0].ID != current {
		t.Fatalf("the new server's manager sees %+v, %v; want only %s", list, err, current)
	}
}

func TestAdminsNeverSeeTheArchivesOfADeletedProtectedServer(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	owner, admin := newUser(t, "user", "guarded"), newUser(t, "admin", "guardedadmin")
	now := mustNow()
	expires := now.Add(30 * reaper.Day)
	retire := func(name string) {
		t.Helper()
		mustExec(t, `UPDATE servers SET retire_requested_at = now(), retire_delete = true WHERE name = $1`, name)
		if err := st.DeleteServerRow(ctx, name, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name      string
		protected bool
		end       func(name string)
	}{
		{"protected", true, retire},
		{"vanished", true, func(name string) {
			mustExec(t, `UPDATE servers SET created_at = now() - interval '1 hour' WHERE name = $1`, name)
		}},
		{"open", false, retire},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sfx := suffix(t)
			name := tc.name + "-" + sfx
			archive, late, next := "bk-archive-"+sfx, "bk-late-"+sfx, "bk-next-"+sfx
			seen := func(id string) (inList, reachable bool) {
				t.Helper()
				list, _, err := repo.BackupsForAdmin(ctx, admin.ID, api.BackupListOpts{Server: name, Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				b, err := repo.BackupByID(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				return slices.ContainsFunc(list, func(v api.BackupView) bool { return v.ID == id }), !b.Guarded
			}
			want := func(id string, open bool, when string) {
				t.Helper()
				if inList, reachable := seen(id); inList != open || reachable != open {
					t.Errorf("%s: an admin sees %s = %v, reaches it = %v; want %v", when, id, inList, reachable, open)
				}
			}

			seedOwnedServer(t, name, owner.ID, false)
			mustExec(t, `UPDATE servers SET protected = $2 WHERE name = $1`, name, tc.protected)
			seedWorldCopy(t, archive, name, owner.ID, "manual", now.Add(-time.Hour), expires)
			tc.end(name)
			if tc.name != "vanished" {
				want(archive, !tc.protected, "after the deletion")
				if err := st.InsertBackup(ctx, reaper.BackupRecord{ID: late, ServerName: name, FormerOwner: owner.ID,
					BackupRef: "/archives/" + late, SizeBytes: 1, Reason: "manual", ExpiresAt: expires}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { mustExec(t, `DELETE FROM world_backups WHERE id = $1`, late) })
				want(late, !tc.protected, "recorded after the deletion")
			}

			if err := repo.SeedServer(ctx, name, name, 100, 128, 1); err != nil {
				t.Fatal(err)
			}
			seedWorldCopy(t, next, name, "", "manual", now.Add(time.Minute), expires)
			want(archive, !tc.protected, "after the name was reused")
			want(next, true, "of the server that reuses the name")
			list, _, err := repo.BackupsForUser(ctx, owner.ID, api.BackupListOpts{Server: name, Limit: 10})
			if err != nil || !slices.ContainsFunc(list, func(v api.BackupView) bool { return v.ID == archive }) {
				t.Errorf("the former owner sees %+v, %v; want %s among them", list, err, archive)
			}
		})
	}
}

func TestUpgradeGuardsTheArchivesOfDeletedProtectedServers(t *testing.T) {
	ctx := context.Background()
	drv, ms := emptySchema(t)
	earlier := slices.DeleteFunc(slices.Clone(ms), func(m store.Migration) bool { return m.Version >= 66 })
	if _, err := store.Up(ctx, drv, earlier); err != nil {
		t.Fatalf("migrate to the earlier schema: %v", err)
	}
	const server = `INSERT INTO servers (name, protected, deleted_at, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, $2, $3, 100, 128, 1)`
	const backup = `INSERT INTO world_backups (id, server_name, backup_ref, reason, expires_at) VALUES ($1, $1, $1, 'manual', now() + interval '1 day')`
	want := map[string]bool{"live": false, "deleted": false, "protected": false, "protected-deleted": true}
	for name := range want {
		deleted := sql.NullTime{Time: mustNow(), Valid: strings.HasSuffix(name, "deleted")}
		if _, err := drv.DB().Exec(server, name, strings.HasPrefix(name, "protected"), deleted); err != nil {
			t.Fatal(err)
		}
		if _, err := drv.DB().Exec(backup, name); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := store.Up(ctx, drv, ms); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	upgraded := api.NewPGRepo(drv.DB())
	for name, guarded := range want {
		if b, err := upgraded.BackupByID(ctx, name); err != nil || b.Guarded != guarded {
			t.Errorf("the backup of %s = (%+v, %v), want guarded %v", name, b, err, guarded)
		}
	}
}

func TestABackupFromAWrongClockHidesNoLaterOne(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "user", "clock")
	name := "clock-" + sfx
	seedOwnedServer(t, name, owner.ID, false)
	now := mustNow()
	mustExec(t, `UPDATE servers SET created_at = $2, last_active_at = $3 WHERE name = $1`, name, now.Add(-48*time.Hour), now.Add(-time.Minute))
	expires := now.Add(60 * reaper.Day)
	seedWorldCopy(t, "bk-future-"+sfx, name, owner.ID, "scheduled", now.Add(30*reaper.Day), expires)

	due, err := repo.ScheduledBackupCandidates(ctx, now, false)
	if err != nil || !slices.ContainsFunc(due, func(c api.ScheduledCandidate) bool { return c.Name == name }) {
		t.Fatalf("servers due a backup = %+v, %v; want %s among them", due, err, name)
	}
	later := "bk-later-" + sfx
	seedWorldCopy(t, later, name, owner.ID, "scheduled", now, expires)
	if b, err := repo.LatestWorldCopy(ctx, name); err != nil || b.ID != later {
		t.Fatalf("LatestWorldCopy = (%+v, %v), want %s", b, err, later)
	}
}

func TestUpgradeKeepsTheOrderOfStoredBackups(t *testing.T) {
	ctx := context.Background()
	drv, ms := emptySchema(t)
	var earlier []store.Migration
	for _, m := range ms {
		if m.Version < 63 {
			earlier = append(earlier, m)
		}
	}
	if _, err := store.Up(ctx, drv, earlier); err != nil {
		t.Fatalf("migrate to the earlier schema: %v", err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := drv.DB().Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	now := mustNow()
	ago := func(hours int) time.Time { return now.Add(-time.Duration(hours) * time.Hour) }
	exec(`INSERT INTO users (id, username, role) VALUES ('owner', 'owner', 'user')`)
	for _, s := range []struct {
		name    string
		claimed time.Time
	}{{"kept", ago(20)}, {"reclaimed", ago(1)}, {"restored", ago(20)}, {"ahead", ago(20)}} {
		exec(`INSERT INTO servers (name, owner_id, created_at, claimed_at, cached_cpu_milli, cached_memory_mb, cached_storage_mb)
			VALUES ($1, 'owner', $2, $3, 100, 128, 1)`, s.name, ago(30), s.claimed)
		for _, b := range []struct {
			id    string
			taken time.Time
		}{{"-new", ago(5)}, {"-old", ago(10)}} {
			exec(`INSERT INTO world_backups (id, server_name, former_owner, backup_ref, reason, created_at, expires_at)
				VALUES ($1, $2, 'owner', $1, 'manual', $3, $4)`, s.name+b.id, s.name, b.taken, now.Add(reaper.Day))
		}
	}
	for name, restored := range map[string]time.Time{"restored": ago(2), "ahead": ago(-2)} {
		exec(`UPDATE servers SET restored_backup_id = name || '-old', restored_at = $2 WHERE name = $1`, name, restored)
	}

	if _, err := store.Up(ctx, drv, ms); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	upgraded := api.NewPGRepo(drv.DB())
	for name, want := range map[string]string{"kept": "kept-new", "restored": "restored-old", "ahead": "ahead-old"} {
		if b, err := upgraded.LatestWorldCopy(ctx, name); err != nil || b.ID != want {
			t.Errorf("LatestWorldCopy of %s = (%+v, %v), want %s", name, b, err, want)
		}
	}
	if b, err := upgraded.LatestWorldCopy(ctx, "reclaimed"); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("LatestWorldCopy of a server claimed after its backups = (%+v, %v), want ErrNotFound", b, err)
	}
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

func TestADeletedBackupWaitsForTheRestoreThatReadsIt(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	sfx := suffix(t)
	owner := newUser(t, "user", "awaited")
	name := "awaited-" + sfx
	seedOwnedServer(t, name, owner.ID, false)

	now := mustNow()
	id := "bk-awaited-" + sfx
	seedWorldCopy(t, id, name, owner.ID, "manual", now.Add(-time.Hour), now.Add(-time.Minute))
	mustExec(t, `UPDATE world_backups SET offsite_at = now() WHERE id = $1`, id)
	if err := repo.HoldBackup(ctx, id, now.Add(time.Hour)); err != nil {
		t.Fatalf("HoldBackup: %v", err)
	}
	if err := repo.ExpireBackup(ctx, id, now); err != nil {
		t.Fatalf("ExpireBackup: %v", err)
	}

	check := func(want bool) {
		t.Helper()
		expired, err := st.ListExpiredBackups(ctx, now)
		if err != nil {
			t.Fatalf("ListExpiredBackups: %v", err)
		}
		if got := slices.ContainsFunc(expired, func(b reaper.StoredBackup) bool { return b.ID == id }); got != want {
			t.Errorf("up for deletion = %v, want %v", got, want)
		}
		refs, err := offsite.PGCatalog{DB: db}.ExpiredRefs(ctx, now)
		if err != nil {
			t.Fatalf("ExpiredRefs: %v", err)
		}
		if got := slices.Contains(refs, "/archives/"+id+".tar.gz"); got != want {
			t.Errorf("its off-site copy is up for deletion = %v, want %v", got, want)
		}
		removed := false
		deleted, err := st.DeleteBackup(ctx, id, now, func() error { removed = true; return nil })
		if err != nil || deleted != want || removed != want {
			t.Errorf("DeleteBackup = (%v, %v), archive removed %v; want %v", deleted, err, removed, want)
		}
	}
	check(false)
	mustExec(t, `UPDATE world_backups SET held_until = now() - interval '1 minute' WHERE id = $1`, id)
	check(true)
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
