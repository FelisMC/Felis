//go:build pgint

package pgint

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/store"
)

// check compares the single value each query returns with the expected one; a missing row counts as empty.
func (r *restoreRig) check(t *testing.T, want map[string]string) {
	t.Helper()
	r.with(t, r.url, func(d *store.PostgresDriver) {
		for q, w := range want {
			var got string
			if err := d.DB().QueryRow(`SELECT coalesce((` + q + `)::text, '')`).Scan(&got); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			if got != w {
				t.Errorf("%s = %q, want %q", q, got, w)
			}
		}
	})
}

func (r *restoreRig) mustRestore(t *testing.T, bundle string, mut func(*dbbackup.RestoreOptions)) {
	t.Helper()
	if _, err := r.restore(bundle, mut); err != nil {
		t.Fatalf("restore: %v", err)
	}
}

const (
	aliceSession = `INSERT INTO sessions (token_hash, user_id, expires_at)
		SELECT 'pgint-session', id, now() + interval '1 day' FROM users WHERE username = 'alice'`
	deleteBobServer = `UPDATE servers SET deleted_at = now(), owner_id = NULL WHERE name = 'bob-smp'`
)

func TestDBRestoreKeepsWhatHappenedSinceTheBackup(t *testing.T) {
	r := newRestoreRig(t)
	r.seed(t)
	r.exec(t, r.url,
		`UPDATE servers SET retire_requested_at = now(), retire_delete = true WHERE name = 'alice-smp'`,
		aliceSession,
		`INSERT INTO api_tokens (id, user_id, name, prefix, token_hash) SELECT 'k1', id, 'ci', 'felis_pat_k1', 'h1' FROM users WHERE username = 'alice'`)
	bundle := r.backup(t)

	r.exec(t, r.url,
		`UPDATE servers SET retire_requested_at = NULL, retire_delete = false WHERE name = 'alice-smp'`,
		`UPDATE sessions SET revoked_at = now()`,
		`UPDATE api_tokens SET revoked_at = now()`,
		deleteBobServer,
		`INSERT INTO users (id, username, role) VALUES ('pgint-dave', 'dave', 'user')`,
		`INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb, owner_id)
			SELECT 'late-smp', 500, 1024, 2048, id FROM users WHERE username = 'bob'`,
		`INSERT INTO server_aliases (subdomain, server_name) VALUES ('late', 'late-smp')`,
		`INSERT INTO server_allowlist (server_name, mc_uuid) VALUES ('late-smp', '00000000-0000-4000-8000-000000000001')`,
		`INSERT INTO server_collaborators (server_name, user_id, role)
			SELECT 'late-smp', id, 'manager' FROM users WHERE username IN ('alice', 'dave')`,
		`INSERT INTO server_schedules (server_name, owner_id, label, steps, timezone, created_by, author_id)
			SELECT 'late-smp', id, 'nightly', '[{"type": "backup"}]', 'UTC', 'dave', 'pgint-dave' FROM users WHERE username = 'bob'`,
		`INSERT INTO world_backups (id, server_name, backup_ref, reason, expires_at)
			VALUES ('bk-late', 'alice-smp', '/archives/bk-late.tar.gz', 'manual', now() + interval '30 days')`)

	r.mustRestore(t, bundle, func(o *dbbackup.RestoreOptions) { o.Reconcile = dbbackup.ReconcileInstall })
	r.check(t, map[string]string{
		`SELECT count(*) FROM servers WHERE name = 'alice-smp' AND deleted_at IS NULL AND retire_requested_at IS NULL AND NOT retire_delete`: "1",
		`SELECT count(*) FROM servers WHERE name = 'bob-smp' AND deleted_at IS NULL`:                                                         "0",
		`SELECT u.username FROM servers s JOIN users u ON u.id = s.owner_id WHERE s.name = 'late-smp' AND s.deleted_at IS NULL`:              "bob",
		`SELECT server_name FROM server_aliases WHERE subdomain = 'late'`:                                                                    "late-smp",
		`SELECT count(*) FROM server_allowlist WHERE server_name = 'late-smp'`:                                                               "1",
		`SELECT string_agg(u.username, ',') FROM server_collaborators c JOIN users u ON u.id = c.user_id WHERE c.server_name = 'late-smp'`:   "alice",
		`SELECT count(*) FROM server_schedules WHERE server_name = 'late-smp' AND label = 'nightly' AND author_id IS NULL`:                   "1",
		`SELECT status FROM world_backups WHERE id = 'bk-late'`:                                                                              "present",
		`SELECT count(*) FROM sessions WHERE revoked_at IS NULL`:                                                                             "0",
		`SELECT count(*) FROM api_tokens WHERE revoked_at IS NULL`:                                                                           "0",
	})
}

func TestDBRestoreCountsANewWorldBackupAsNewer(t *testing.T) {
	ctx := context.Background()
	r := newRestoreRig(t)
	r.seed(t)
	bundle := r.backup(t)

	const insertBackup = `INSERT INTO world_backups (id, server_name, former_owner, backup_ref, reason, expires_at)
		SELECT $1::text, name, owner_id, '/archives/' || $1::text || '.tar.gz', 'manual', now() + interval '30 days' FROM servers WHERE name = 'alice-smp'`
	add := func(d *store.PostgresDriver, id string) {
		if _, err := d.DB().Exec(insertBackup, id); err != nil {
			t.Fatalf("add %s: %v", id, err)
		}
	}
	r.with(t, r.url, func(d *store.PostgresDriver) {
		for _, id := range []string{"bk-1", "bk-2", "bk-3"} {
			add(d, id)
		}
		if err := api.NewPGRepo(d.DB()).RecordRestore(ctx, "alice-smp", "/archives/bk-3.tar.gz", time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	r.exec(t, r.url, `UPDATE world_backups SET status = 'deleted', deleted_at = now()`)

	r.mustRestore(t, bundle, func(o *dbbackup.RestoreOptions) { o.Reconcile = dbbackup.ReconcileInstall })
	r.with(t, r.url, func(d *store.PostgresDriver) {
		add(d, "bk-4")
		b, err := api.NewPGRepo(d.DB()).LatestWorldCopy(ctx, "alice-smp")
		if err != nil || b.ID != "bk-4" {
			t.Errorf("LatestWorldCopy = (%+v, %v), want the backup made after the restore", b, err)
		}
	})
}

func TestDBRestoreOntoANewHostKeepsExpiringWorldBackups(t *testing.T) {
	r := newRestoreRig(t)
	r.seed(t)
	r.exec(t, r.url,
		`UPDATE servers SET retire_requested_at = now(), retire_delete = true WHERE name = 'alice-smp'`,
		aliceSession,
		`INSERT INTO world_backups (id, server_name, backup_ref, reason, expires_at)
			VALUES ('bk-expiring', 'bob-smp', '/archives/bk-expiring.tar.gz', 'manual', now() + interval '1 hour')`)
	bundle := r.backup(t)
	r.exec(t, r.url, deleteBobServer)

	r.mustRestore(t, bundle, ontoANewHost)
	r.check(t, map[string]string{
		`SELECT count(*) FROM world_backups WHERE id = 'bk-expiring' AND status = 'present' AND expires_at > now() + interval '6 days'`: "1",
		`SELECT count(*) FROM servers WHERE deleted_at IS NULL AND name IN ('alice-smp', 'bob-smp')`:                                    "2",
		`SELECT count(*) FROM servers WHERE retire_requested_at IS NOT NULL OR retire_delete`:                                           "0",
		`SELECT count(*) FROM sessions WHERE revoked_at IS NULL`:                                                                        "0",
	})
}

// worldBackup records a backup of server, made age ago under its present owner.
func worldBackup(server, id, age string) string {
	return fmt.Sprintf(`INSERT INTO world_backups (id, server_name, former_owner, backup_ref, reason, created_at, expires_at)
		SELECT '%[1]s', name, owner_id, '/archives/%[1]s.tar.gz', 'manual', now() - interval '%[2]s', now() + interval '1 day'
		FROM servers WHERE name = '%[3]s'`, id, age, server)
}

func ontoANewHost(o *dbbackup.RestoreOptions) {
	o.Reconcile, o.SkipSafetyBackup = dbbackup.ReconcileRebuild, true
}

func TestDBRestoreOntoANewHostTakesTheWorldsOfTheLostHost(t *testing.T) {
	r := newRestoreRig(t)
	r.seed(t)
	r.exec(t, r.url, worldBackup("alice-smp", "bk-lost-host", "1 hour"))
	bundle := r.backup(t)
	r.exec(t, r.url, worldBackup("alice-smp", "bk-new-host", "1 minute"))

	r.mustRestore(t, bundle, ontoANewHost)
	r.with(t, r.url, func(d *store.PostgresDriver) {
		b, err := api.NewPGRepo(d.DB()).LatestWorldCopy(context.Background(), "alice-smp")
		if err != nil || b.ID != "bk-lost-host" {
			t.Errorf("LatestWorldCopy = (%+v, %v), want the backup of the lost host", b, err)
		}
	})
	r.check(t, map[string]string{
		`SELECT count(*) FROM world_backups WHERE id = 'bk-new-host' AND status = 'present' AND expires_at > now() + interval '6 days'`: "1",
	})
}

func TestARebuildKnowsTheOwnersBeforeAndAfterIt(t *testing.T) {
	r := newRestoreRig(t)
	r.seed(t)
	r.exec(t, r.url, `INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ('free-smp', 500, 1024, 2048)`)
	bundle := r.backup(t)
	r.exec(t, r.url,
		`UPDATE servers SET owner_id = (SELECT id FROM users WHERE username = 'bob') WHERE name = 'alice-smp'`,
		`UPDATE servers SET owner_id = NULL, protected = true WHERE name = 'bob-smp'`)
	check := func(when string, want map[string]string) {
		t.Helper()
		r.with(t, r.url, func(d *store.PostgresDriver) {
			owners, err := dbbackup.WorldOwners(context.Background(), d.DB())
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"alice", "bob"} {
				var id string
				if err := d.DB().QueryRow(`SELECT id FROM users WHERE username = $1`, name).Scan(&id); err != nil {
					t.Fatal(err)
				}
				for server, owner := range owners {
					if owner == id {
						owners[server] = name
					}
				}
			}
			if !maps.Equal(owners, want) {
				t.Errorf("owners %s the rebuild = %v, want %v", when, owners, want)
			}
		})
	}

	check("before", map[string]string{"alice-smp": "bob", "bob-smp": dbbackup.Unclaimable, "free-smp": ""})
	r.mustRestore(t, bundle, ontoANewHost)
	check("after", map[string]string{"alice-smp": "alice", "bob-smp": "bob", "free-smp": ""})
}

func TestARepeatedRebuildTakesNoWorldMadeOnTheNewHost(t *testing.T) {
	const orderVersion = 63
	ctx := context.Background()
	ms, err := store.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	order := ms[slices.IndexFunc(ms, func(m store.Migration) bool { return m.Version == orderVersion })]
	for _, tc := range []struct {
		name             string
		dropOrder, order []string
	}{
		{name: "bundle of this version"},
		{"bundle of a version without the order of backups",
			[]string{`ALTER TABLE world_backups DROP COLUMN seq`, `ALTER TABLE servers DROP COLUMN world_seq`}, []string{order.SQL}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRestoreRig(t)
			r.seed(t)
			// The lost host's clock ran an hour ahead.
			r.exec(t, r.url, append(tc.dropOrder, worldBackup("alice-smp", "bk-lost-host", "-1 hour"))...)
			bundle := r.backup(t)
			r.mustRestore(t, bundle, ontoANewHost)
			r.exec(t, r.url, append(tc.order, worldBackup("alice-smp", "bk-empty-alice", "0 hours"), worldBackup("bob-smp", "bk-empty-bob", "0 hours"))...)

			r.with(t, r.url, func(d *store.PostgresDriver) {
				rp := api.NewPGRepo(d.DB())
				if b, err := rp.WorldCopyForRebuild(ctx, "alice-smp"); err != nil || b.ID != "bk-lost-host" {
					t.Errorf("the rebuild restores (%+v, %v), want the backup of the lost host", b, err)
				}
				if b, err := rp.WorldCopyForRebuild(ctx, "bob-smp"); !errors.Is(err, api.ErrNotFound) {
					t.Errorf("the rebuild restores (%+v, %v) into a server the lost host never backed up, want none", b, err)
				}
			})
		})
	}
}

func TestDBRestoreOntoANewHostTellsLaterWorldRestoresApart(t *testing.T) {
	ctx := context.Background()
	r := newRestoreRig(t)
	r.seed(t)
	r.exec(t, r.url, worldBackup("alice-smp", "bk-older", "2 hours"), worldBackup("alice-smp", "bk-newer", "1 hour"))
	bundle := r.backup(t)
	beforeRebuild := time.Now()

	r.mustRestore(t, bundle, ontoANewHost)
	r.with(t, r.url, func(d *store.PostgresDriver) {
		rp := api.NewPGRepo(d.DB())
		restoredAt := func(at time.Time) string {
			if err := rp.RecordRestore(ctx, "alice-smp", "/archives/bk-older.tar.gz", at); err != nil {
				t.Fatal(err)
			}
			id, err := rp.RestoredSinceRebuild(ctx, "alice-smp")
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		if id := restoredAt(beforeRebuild); id != "" {
			t.Errorf("a world restored before the rebuild counts as restored from %s since", id)
		}
		if b, err := rp.LatestWorldCopy(ctx, "alice-smp"); err != nil || b.ID != "bk-newer" {
			t.Errorf("LatestWorldCopy = (%+v, %v), want the newest backup of the bundle", b, err)
		}
		if id := restoredAt(time.Now()); id != "bk-older" {
			t.Errorf("a world restored by hand after the rebuild counts as restored from %q, want bk-older", id)
		}
	})
}

func TestDBRestoreKnowsAnAdoptedServerAgain(t *testing.T) {
	ctx := context.Background()
	r := newRestoreRig(t)
	r.seed(t)
	r.exec(t, r.url,
		worldBackup("bob-smp", "bk-bob", "1 hour"),
		`INSERT INTO server_aliases (subdomain, server_name) VALUES ('bob', 'bob-smp')`,
		`INSERT INTO server_collaborators (server_name, user_id, role) SELECT 'bob-smp', id, 'manager' FROM users WHERE username = 'alice'`)
	bundle := r.backup(t)

	// alice-smp is now another server, made for bob seconds after hers.
	r.exec(t, r.url,
		`UPDATE servers SET owner_id = (SELECT id FROM users WHERE username = 'bob'), protected = true, created_at = created_at + interval '10 seconds'
			WHERE name = 'alice-smp'`,
		`DELETE FROM server_aliases WHERE server_name = 'bob-smp'`)
	r.with(t, r.url, func(d *store.PostgresDriver) {
		var created time.Time
		if err := d.DB().QueryRow(`DELETE FROM servers WHERE name = 'bob-smp' RETURNING created_at`).Scan(&created); err != nil {
			t.Fatal(err)
		}
		ok, err := dbbackup.AdoptServer(ctx, d.DB(), "bob-smp", "bob", false, created.Truncate(time.Second).Add(2*time.Second))
		if err != nil || !ok {
			t.Fatalf("AdoptServer = (%v, %v), want true", ok, err)
		}
	})

	r.mustRestore(t, bundle, func(o *dbbackup.RestoreOptions) { o.Reconcile = dbbackup.ReconcileInstall })
	const owner = `SELECT u.username FROM servers s JOIN users u ON u.id = s.owner_id WHERE s.deleted_at IS NULL AND s.name = `
	r.check(t, map[string]string{
		owner + `'bob-smp'`:   "bob",
		owner + `'alice-smp'`: "bob",
		`SELECT server_name FROM server_aliases WHERE subdomain = 'bob'`:                                                                  "bob-smp",
		`SELECT string_agg(u.username, ',') FROM server_collaborators c JOIN users u ON u.id = c.user_id WHERE c.server_name = 'bob-smp'`: "alice",
	})
	r.with(t, r.url, func(d *store.PostgresDriver) {
		if b, err := api.NewPGRepo(d.DB()).LatestWorldCopy(ctx, "bob-smp"); err != nil || b.ID != "bk-bob" {
			t.Errorf("LatestWorldCopy = (%+v, %v), want bk-bob", b, err)
		}
	})
}

func TestARecoveredDatabaseGivesAReusedNameToNobody(t *testing.T) {
	ctx := context.Background()
	r := newRestoreRig(t)
	r.seed(t)
	r.exec(t, r.url,
		`UPDATE servers SET created_at = now() - interval '1 day' WHERE name = 'alice-smp'`,
		`INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb, created_at)
			VALUES ('rebuilt-smp', 500, 1024, 2048, now() - interval '1 day')`)
	bundle := r.backup(t)
	afterBackup := time.Now().Add(time.Minute)
	objects := map[string]time.Time{
		"alice-smp":   afterBackup,
		"bob-smp":     afterBackup,
		"rebuilt-smp": time.Now().Add(-time.Hour),
	}
	forgotten := func() (names []string) {
		r.with(t, r.url, func(d *store.PostgresDriver) {
			var err error
			if names, err = dbbackup.ForgetReplacedServers(ctx, d.DB(), objects); err != nil {
				t.Fatal(err)
			}
		})
		return names
	}

	r.mustRestore(t, bundle, func(o *dbbackup.RestoreOptions) { o.Reconcile = dbbackup.ReconcileInstall })
	if got := forgotten(); len(got) != 0 {
		t.Errorf("a restore over a database that could be read forgets %v", got)
	}

	r.exec(t, r.url, `DROP OWNED BY CURRENT_USER`)
	r.mustRestore(t, bundle, func(o *dbbackup.RestoreOptions) {
		o.Reconcile, o.SkipSafetyBackup = dbbackup.ReconcileInstall, true
	})
	if got := forgotten(); !slices.Equal(got, []string{"alice-smp"}) {
		t.Errorf("forgotten after a recovery = %v, want only the server whose name was reused", got)
	}
	r.with(t, r.url, func(d *store.PostgresDriver) {
		if ok, err := dbbackup.AdoptServer(ctx, d.DB(), "alice-smp", "alice", false, afterBackup); err != nil || !ok {
			t.Fatalf("AdoptServer = (%v, %v), want true", ok, err)
		}
	})
	r.check(t, map[string]string{
		`SELECT count(*) FROM servers WHERE name = 'alice-smp' AND deleted_at IS NULL AND protected AND owner_id IS NULL`: "1",
		`SELECT u.username FROM servers s JOIN users u ON u.id = s.owner_id WHERE s.deleted_at IS NULL`:                   "bob",
	})
	if got := forgotten(); len(got) != 0 {
		t.Errorf("the next start of felis-api forgets %v", got)
	}
}

func TestDBRestoreGuardsTheArchivesOfDeletedProtectedServers(t *testing.T) {
	r := newRestoreRig(t)
	r.seed(t)
	r.exec(t, r.url,
		`UPDATE servers SET protected = true, created_at = now() - interval '1 day' WHERE name = 'alice-smp'`,
		worldBackup("alice-smp", "bk-alice", "1 hour"),
		worldBackup("bob-smp", "bk-bob", "1 hour"))
	bundle := r.backup(t)
	r.exec(t, r.url, `UPDATE servers SET protected = true WHERE name = 'bob-smp'`, deleteBobServer)

	// Another server takes the name of alice-smp.
	reused := time.Now().Add(time.Minute)
	r.exec(t, r.url,
		`UPDATE servers SET deleted_at = now(), owner_id = NULL WHERE name = 'alice-smp'`,
		`UPDATE servers SET deleted_at = NULL, protected = false, created_at = now() WHERE name = 'alice-smp'`)
	r.mustRestore(t, bundle, func(o *dbbackup.RestoreOptions) { o.Reconcile = dbbackup.ReconcileInstall })
	r.check(t, map[string]string{
		`SELECT string_agg(id, ',' ORDER BY id) FROM world_backups WHERE guarded`: "bk-alice,bk-bob",
		`SELECT protected FROM servers WHERE name = 'alice-smp'`:                  "false",
	})

	r.exec(t, r.url, `DROP OWNED BY CURRENT_USER`)
	r.mustRestore(t, bundle, func(o *dbbackup.RestoreOptions) {
		o.Reconcile, o.SkipSafetyBackup = dbbackup.ReconcileInstall, true
	})
	r.with(t, r.url, func(d *store.PostgresDriver) {
		if _, err := dbbackup.ForgetReplacedServers(context.Background(), d.DB(), map[string]time.Time{"alice-smp": reused}); err != nil {
			t.Fatal(err)
		}
	})
	r.check(t, map[string]string{`SELECT string_agg(id, ',' ORDER BY id) FROM world_backups WHERE guarded`: "bk-alice"})
}

func TestAdoptServer(t *testing.T) {
	ctx := context.Background()
	owner := newUser(t, "user", "adopt")
	name := "adopt-" + suffix(t)
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM server_collaborators WHERE server_name = $1`,
			`DELETE FROM server_aliases WHERE server_name = $1`,
			`DELETE FROM servers WHERE name = $1`,
		} {
			_, _ = db.ExecContext(ctx, q, name)
		}
	})
	mustExec(t, `INSERT INTO servers (name, deleted_at) VALUES ($1, now())`, name)
	mustExec(t, `INSERT INTO server_collaborators (server_name, user_id, role) VALUES ($1, $2, 'manager')`, name, owner.ID)

	if ok, err := dbbackup.AdoptServer(ctx, db, name, name, false, time.Now()); err != nil || !ok {
		t.Fatalf("AdoptServer of a server without a live row = (%v, %v), want true", ok, err)
	}
	rec, err := repo.ServerByName(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Protected || rec.OwnerID != "" || rec.Subdomain != name {
		t.Errorf("adopted server: protected %v, owner %q, subdomain %q; want protected, unowned, %q", rec.Protected, rec.OwnerID, rec.Subdomain, name)
	}
	if rowExists(t, `SELECT 1 FROM server_collaborators WHERE server_name = $1`, name) {
		t.Error("the collaborator of the earlier server still has access")
	}

	mustExec(t, `UPDATE servers SET owner_id = $2 WHERE name = $1`, name, owner.ID)
	if ok, err := dbbackup.AdoptServer(ctx, db, name, name, false, time.Now()); err != nil || ok {
		t.Fatalf("AdoptServer of a recorded server = (%v, %v), want false", ok, err)
	}
	if rec, err := repo.ServerByName(ctx, name); err != nil || rec.OwnerID != owner.ID {
		t.Errorf("the recorded server after AdoptServer = (%+v, %v), want owner %s", rec, err, owner.ID)
	}
}
