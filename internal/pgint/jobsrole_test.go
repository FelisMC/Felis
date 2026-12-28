//go:build pgint

package pgint

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"felis.lolicon.best/internal/archivepolicy"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/mailsettings"
	"felis.lolicon.best/internal/reaper"
	"felis.lolicon.best/internal/store"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestJobsRoleRunsTheBackupAndReaperJobsAndReadsNoCredentials(t *testing.T) {
	ctx := context.Background()
	const role = "felis_jobs"
	mustExec(t, "CREATE ROLE "+role+" LOGIN PASSWORD 'pgint'")
	t.Cleanup(func() {
		for _, stmt := range []string{"DROP OWNED BY " + role, "DROP ROLE " + role} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Errorf("%s: %v", stmt, err)
			}
		}
	})
	if err := store.GrantJobsRole(ctx, db, role); err != nil {
		t.Fatalf("GrantJobsRole: %v", err)
	}
	dsn, err := url.Parse(os.Getenv("FELIS_TEST_PG_URL"))
	if err != nil {
		t.Fatal(err)
	}
	dsn.User = url.UserPassword(role, "pgint")
	drv, err := store.Open(ctx, dsn.String())
	if err != nil {
		t.Fatalf("open as %s: %v", role, err)
	}
	defer drv.Close()
	jobs := drv.DB()

	u := newUser(t, "user", "jobsrole")
	sfx := suffix(t)
	idle, retiring := "jri-"+sfx, "jrr-"+sfx
	seedOwnedServer(t, idle, u.ID, false)
	seedOwnedServer(t, retiring, u.ID, false)
	mustExec(t, `UPDATE servers SET retire_requested_at = now(), retire_delete = true, protected = true WHERE name = $1`, retiring)
	mustExec(t, `INSERT INTO server_allowlist (server_name, mc_uuid) VALUES ($1, $2)`, idle, testUUID(t))
	mustExec(t, `INSERT INTO server_aliases (subdomain, server_name) VALUES ($1, $2)`, retiring+"-a", retiring)

	st := reaper.NewPGStore(jobs)
	now := time.Now()
	bk := "bk-jobsrole-" + sfx
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"read the schema version", func() error { _, err := store.ReadSchema(ctx, drv); return err }},
		{"read the retention policy", func() error { c := reaper.DefaultConfig(); return archivepolicy.ApplyFrom(ctx, jobs, &c) }},
		{"read the confirmed copies", func() error { _, err := backupjob.Confirmed(ctx, jobs, bk); return err }},
		{"read the mail relay", func() error { _, err := mailsettings.Read(ctx, jobs); return err }},
		{"look up an owner's email", func() error {
			if _, err := st.VerifiedEmail(ctx, u.ID); !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			return nil
		}},
		{"list servers", func() error { _, err := st.ListActiveServers(ctx); return err }},
		{"mark a removal as started", func() error {
			c, found, err := st.ActiveServer(ctx, retiring)
			if err != nil || !found {
				return fmt.Errorf("ActiveServer = (found %v, %v)", found, err)
			}
			return st.StartRemoval(ctx, c)
		}},
		{"record a backup", func() error {
			return st.InsertBackup(ctx, reaper.BackupRecord{ID: bk, ServerName: idle, FormerOwner: u.ID,
				BackupRef: "/archives/" + bk + ".tar.gz", SizeBytes: 1, Reason: "inactive_15d", ExpiresAt: now.Add(time.Hour)})
		}},
		{"name the state of a world", func() error { _, err := st.WorldMark(ctx, idle); return err }},
		{"find a fresh backup", func() error { _, _, err := st.FreshBackup(ctx, idle, ""); return err }},
		{"look for a newer backup", func() error { _, err := st.BackupSince(ctx, idle, now); return err }},
		{"drop an unfinished creation", func() error { _, err := st.DropUnmade(ctx, idle, now); return err }},
		{"record the run", func() error { _, err := st.BeginRun(ctx, now, false); return err }},
		{"announce the removal", func() error { return st.SetIdleNotice(ctx, idle, now) }},
		{"warn three days ahead", func() error { return st.MarkWarned(ctx, idle, reaper.Tier3d, now) }},
		{"warn one day ahead", func() error { return st.MarkWarned(ctx, idle, reaper.Tier1d, now) }},
		{"restart the idle clock", func() error { return st.RestartClock(ctx, idle, now) }},
		{"total the stored backups", func() error { _, err := st.PresentBackupBytes(ctx); return err }},
		{"list evictable backups", func() error { _, err := st.EvictableBackups(ctx); return err }},
		{"list backups past the keep count", func() error { _, err := st.ExcessBackups(ctx, idle, u.ID, "manual", 1, ""); return err }},
		{"list expired backups", func() error { _, err := st.ListExpiredBackups(ctx, now); return err }},
		{"list backups to read back", func() error { _, err := st.BackupsToVerify(ctx, now, 10); return err }},
		{"mark a backup verified", func() error { return st.MarkBackupVerified(ctx, bk, "", now) }},
		{"mark a backup corrupt", func() error { return st.MarkBackupCorrupt(ctx, bk, now) }},
		{"list live archives", func() error { _, err := st.LiveBackupRefs(ctx); return err }},
		{"delete a backup", func() error { _, err := st.DeleteBackup(ctx, bk, now, func() error { return nil }); return err }},
		{"release an idle world", func() error { return st.ReleaseWorld(ctx, idle, now, func(string) error { return nil }) }},
		{"delete a retired server", func() error { return st.DeleteServerRow(ctx, retiring, now) }},
		{"write the audit log", func() error {
			return st.Audit(ctx, reaper.AuditRecord{Action: "reaper.released", ServerName: idle, FormerOwner: u.ID})
		}},
	} {
		if err := step.run(); err != nil {
			t.Errorf("%s as %s: %v", step.name, role, err)
		}
	}
	var released, deleted bool
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT owner_id IS NULL FROM servers WHERE name = $1),
		(SELECT deleted_at IS NOT NULL FROM servers WHERE name = $2)`, idle, retiring).Scan(&released, &deleted); err != nil {
		t.Fatal(err)
	}
	if !released || !deleted {
		t.Errorf("as %s: idle world released = %v, retired server deleted = %v; want both", role, released, deleted)
	}

	for _, q := range []string{
		"SELECT owner_password_hash FROM users LIMIT 1",
		"SELECT 1 FROM sessions LIMIT 1",
		"SELECT 1 FROM api_tokens LIMIT 1",
		"SELECT 1 FROM trusted_devices LIMIT 1",
		"SELECT 1 FROM audit_logs LIMIT 1",
		"UPDATE users SET role = 'owner' WHERE id = '" + u.ID + "'",
	} {
		_, err := jobs.ExecContext(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%s as %s: err = %v, want insufficient_privilege", q, role, err)
		}
	}
}
