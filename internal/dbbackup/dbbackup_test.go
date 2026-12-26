package dbbackup

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The fake psql writes replayed rows back only when its input ends in COMMIT, so rollback on failure is observable.

const fakePGDump = `#!/bin/sh
D="$FAKE_DIR"
if [ "$1" = "--version" ]; then echo "pg_dump (PostgreSQL) 13.23"; exit 0; fi
printf '%s\n' "$*" > "$D/pg_dump.args"
printf '%s' "$PGPASSWORD" > "$D/pg_dump.password"
[ -f "$D/dump_fail" ] && { echo "pg_dump: error: connection refused" >&2; exit 1; }
[ -f "$D/dump_denied" ] && { printf 'pg_dump: error: query failed: ERROR:  permission denied for table servers_preserve\npg_dump: error: query was: LOCK TABLE public.servers_preserve IN ACCESS SHARE MODE\n' >&2; exit 1; }
for a in "$@"; do case "$a" in --file=*|-f) echo "pg_dump: the archive must come back on stdout" >&2; exit 2;; esac; done
if [ -f "$D/dump_garbage" ]; then echo garbage; exit 0; fi
printf 'PGDMP\n'; cat "$D/db"
`

const fakePGRestore = `#!/bin/sh
D="$FAKE_DIR"
list=0
for a in "$@"; do case "$a" in --list) list=1;; -*) ;; *) echo "pg_restore: the archive must arrive on stdin, got $a" >&2; exit 2;; esac; done
in="$D/restore.in.$$"
cat > "$in"
head -n 1 "$in" | grep -q '^PGDMP$' || { rm -f "$in"; echo "pg_restore: error: input file does not appear to be a valid archive" >&2; exit 1; }
[ $list = 1 ] && { rm -f "$in"; echo "; Archive created"; exit 0; }
echo "-- restore script"
tail -n +2 "$in" | sed 's/^/DATA /'
rm -f "$in"
[ -f "$D/restore_fail" ] && { echo "pg_restore: error: could not read input" >&2; exit 1; }
exit 0
`

const fakePSQL = `#!/bin/sh
D="$FAKE_DIR"
printf '%s\n' "$@" > "$D/psql.args"
q=""
while [ $# -gt 0 ]; do case "$1" in -c) q="$2"; shift;; esac; shift; done
if [ -n "$q" ]; then
  case "$q" in
    *schema_migrations*) cat "$D/schema" 2>/dev/null || echo 21;;
    *pg_stat_activity*) cat "$D/clients" 2>/dev/null || echo 0;;
    *"FROM users"*) cat "$D/counts" 2>/dev/null || echo "3|2";;
  esac
  exit 0
fi
cat > "$D/psql.in"
# The freshness record is its own psql call; keep it apart from the replay.
if ! head -n 1 "$D/psql.in" | grep -q '^BEGIN;$'; then
  mv "$D/psql.in" "$D/record.stdin"; cp "$D/psql.args" "$D/record.args"; exit 0
fi
mv "$D/psql.in" "$D/psql.stdin"
[ -f "$D/psql_fail" ] && { echo 'ERROR:  relation "x" already exists' >&2; exit 3; }
tail -n 1 "$D/psql.stdin" | grep -q '^COMMIT;$' || exit 0
grep '^DATA ' "$D/psql.stdin" | sed 's/^DATA //' > "$D/db"
`

const fakeExec = `#!/bin/sh
D="$FAKE_DIR"
pre=""
while [ $# -gt 0 ] && [ "$1" != "--" ]; do pre="$pre $1"; shift; done
shift
printf '%s\n' "$pre" >> "$D/exec.args"
exec env -i FAKE_DIR="$D" PATH="$PATH" "$@"
`

const testURL = "postgres://felis:s3cret-pw@127.0.0.1:5432/felis?sslmode=disable"

const podConn = "host=/var/run/postgresql port=5432 dbname=felis user=felis"

type fakePG struct {
	dir   string
	tools Tools
}

func newFakePG(t *testing.T, db string) *fakePG {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	f := &fakePG{dir: dir, tools: Tools{
		PGDump: write("pg_dump", fakePGDump), PGRestore: write("pg_restore", fakePGRestore), PSQL: write("psql", fakePSQL),
	}}
	f.setDB(t, db)
	t.Setenv("FAKE_DIR", dir)
	return f
}

func newFakePod(t *testing.T, db string) *fakePG {
	t.Helper()
	f := newFakePG(t, db)
	ex := filepath.Join(f.dir, "kubectl")
	if err := os.WriteFile(ex, []byte(fakeExec), 0o755); err != nil {
		t.Fatal(err)
	}
	f.tools.Exec = []string{ex, "exec", "-i", "-n", "felis", "deploy/felis-postgres", "-c", "postgres", "--"}
	f.tools.Conn = podConn
	return f
}

func (f *fakePG) execRuns(t *testing.T) int {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(f.dir, "exec.args"))
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "deploy/felis-postgres -c postgres") {
			n++
		}
	}
	return n
}

func (f *fakePG) setDB(t *testing.T, s string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "db"), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fakePG) db(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *fakePG) flag(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func stateDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	for name, body := range map[string]string{
		"secrets.env":     "DB_PASSWORD=s3cret-pw\n",
		"felis.host.toml": "[database]\n",
		"bootstrap.done":  "2026-09-24T00:00:00Z\n",
	} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(d, "felis.host.toml"), filepath.Join(d, "felis.toml")); err != nil {
		t.Fatal(err)
	}
	return d
}

var t0 = time.Date(2026, 9, 24, 3, 30, 0, 0, time.UTC)

func (pg *fakePG) recorded(t *testing.T) Status {
	t.Helper()
	script, err := os.ReadFile(filepath.Join(pg.dir, "record.stdin"))
	if errors.Is(err, os.ErrNotExist) {
		return Status{}
	}
	if err != nil {
		t.Fatal(err)
	}
	var st Status
	_, v, _ := strings.Cut(string(script), "', '")
	v, _, ok := strings.Cut(v, "'::jsonb")
	if !ok {
		t.Fatalf("freshness record script = %s", script)
	}
	if err := json.Unmarshal([]byte(strings.ReplaceAll(v, "''", "'")), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func at(t time.Time) func() time.Time { return func() time.Time { return t } }

func TestBackupWritesAVerifiableBundle(t *testing.T) {
	pg := newFakePG(t, "users: alice\n")
	dir := filepath.Join(t.TempDir(), "db-backups")
	state := stateDir(t)
	path, err := Backup(context.Background(), BackupOptions{
		DatabaseURL: testURL, Dir: dir, Label: LabelDaily, StateDir: state, Version: "v1.2.3",
		Tools: pg.tools, Now: at(t0),
		ExportServers: func(context.Context) ([]byte, error) { return []byte(`{"kind":"List","items":[]}`), nil },
	})
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if want := filepath.Join(dir, "felis-db-20260924T033000Z-daily.tar"); path != want {
		t.Fatalf("path = %s, want %s", path, want)
	}
	for p, mode := range map[string]os.FileMode{dir: 0o700, path: 0o600, path + ".sha256": 0o600} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s mode = %v, want %v", p, info.Mode().Perm(), mode)
		}
	}

	args, _ := os.ReadFile(filepath.Join(pg.dir, "pg_dump.args"))
	if strings.Contains(string(args), "s3cret-pw") {
		t.Errorf("password on the pg_dump command line: %s", args)
	}
	if pw, _ := os.ReadFile(filepath.Join(pg.dir, "pg_dump.password")); string(pw) != "s3cret-pw" {
		t.Errorf("PGPASSWORD = %q", pw)
	}

	m, err := Verify(path)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if m.Label != LabelDaily || m.FelisVersion != "v1.2.3" || m.SchemaVersion != 21 || !m.CreatedAt.Equal(t0) {
		t.Errorf("manifest = %+v", m)
	}
	if m.Counts == nil || *m.Counts != (Counts{Users: 3, Servers: 2}) {
		t.Errorf("counts = %v, want the 3 accounts and 2 servers psql answered", m.Counts)
	}
	if m.Database != (DatabaseInfo{Host: "127.0.0.1", Port: "5432", Name: "felis", User: "felis"}) {
		t.Errorf("database = %+v", m.Database)
	}
	if !strings.Contains(m.PGDumpVersion, "13.23") {
		t.Errorf("pg_dump version = %q", m.PGDumpVersion)
	}
	var names []string
	for _, f := range m.Files {
		names = append(names, f.Name)
	}
	abs, _ := filepath.Abs(state)
	prefix := "state" + filepath.ToSlash(abs) + "/"
	want := []string{"db.dump", prefix + "felis.host.toml", prefix + "felis.toml", prefix + "secrets.env", "k8s/minecraftservers.json"}
	if !slices.Equal(names, want) {
		t.Errorf("members = %v, want %v (bootstrap.done left out)", names, want)
	}
	for _, f := range m.Files {
		if f.Name == prefix+"felis.toml" && f.Link != filepath.Join(state, "felis.host.toml") {
			t.Errorf("symlink recorded as %+v", f)
		}
	}

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".partial") || strings.HasSuffix(e.Name(), ".dump") {
			t.Errorf("leftover %s", e.Name())
		}
	}
}

func failingExport(context.Context) ([]byte, error) {
	return nil, errors.New("connection refused")
}

func TestBackupRequiringServersWritesNothing(t *testing.T) {
	pg := newFakePG(t, "x\n")
	dir := t.TempDir()
	path, err := Backup(context.Background(), BackupOptions{
		DatabaseURL: testURL, Dir: dir, Label: LabelOffsite, Tools: pg.tools, Now: at(t0),
		ExportServers: failingExport, RequireServers: true, Record: true,
	})
	if err == nil || errors.Is(err, ErrServersMissing) || path != "" {
		t.Fatalf("Backup = %q, %v; want a plain failure and no path", path, err)
	}
	if all, _ := List(dir); len(all) != 0 {
		t.Errorf("bundles left behind: %v", all)
	}
	if st := pg.recorded(t); st.Name != "" {
		t.Errorf("recorded %+v for a backup that failed", st)
	}
	path, err = Backup(context.Background(), BackupOptions{
		DatabaseURL: testURL, Dir: dir, Label: LabelOffsite, Tools: pg.tools, Now: at(t0),
		ExportServers:  func(context.Context) ([]byte, error) { return []byte(`{"kind":"List","items":[]}`), nil },
		RequireServers: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if m, err := Verify(path); err != nil || !m.HasServers() || m.ServersError != "" {
		t.Errorf("manifest = %+v, %v", m, err)
	}
}

func TestBackupsWithinOneSecondGetDistinctNames(t *testing.T) {
	pg := newFakePG(t, "x\n")
	dir := t.TempDir()
	o := BackupOptions{DatabaseURL: testURL, Dir: dir, Label: LabelPreRestore, Tools: pg.tools, Now: at(t0)}
	first, err := Backup(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Backup(context.Background(), o)
	if err != nil {
		t.Fatalf("second backup in the same second: %v", err)
	}
	if first == second {
		t.Fatalf("both backups wrote %s", first)
	}
	all, err := List(dir)
	if err != nil || len(all) != 2 || !all[0].Created.After(all[1].Created) {
		t.Fatalf("list = %+v, %v", all, err)
	}
	if _, err := Verify(second); err != nil {
		t.Fatal(err)
	}
}

func TestBackupFailures(t *testing.T) {
	for _, tc := range []struct {
		flag, want string
	}{
		{"dump_fail", "connection refused"},
		{"dump_garbage", "does not read back"},
		{"dump_denied", "sudo -u postgres psql -d felis -c 'ALTER TABLE servers_preserve OWNER TO felis'"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			pg := newFakePG(t, "x\n")
			pg.flag(t, tc.flag, "")
			dir := t.TempDir()
			_, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: dir, Label: LabelDaily, Tools: pg.tools, Now: at(t0)})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if e.Name() != ".lock" {
					t.Errorf("a failed backup left %s behind", e.Name())
				}
			}
		})
	}

	t.Run("bad label and url", func(t *testing.T) {
		pg := newFakePG(t, "x\n")
		if _, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: t.TempDir(), Label: "../x", Tools: pg.tools}); err == nil {
			t.Error("label with a path separator accepted")
		}
		if _, err := Backup(context.Background(), BackupOptions{DatabaseURL: "host=x dbname=y", Dir: t.TempDir(), Label: "daily", Tools: pg.tools}); err == nil {
			t.Error("non-URL database accepted")
		}
	})

	t.Run("stale partials from a crashed run are cleared", func(t *testing.T) {
		pg := newFakePG(t, "x\n")
		dir := t.TempDir()
		stale := filepath.Join(dir, ".felis-db-20260101T000000Z-daily.tar.partial")
		if err := os.WriteFile(stale, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: dir, Label: LabelDaily, Tools: pg.tools, Now: at(t0)}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
			t.Error("stale partial survived")
		}
	})
}

func TestBackupAndRestoreThroughThePod(t *testing.T) {
	pg := newFakePod(t, "users: alice\n")
	dir := t.TempDir()
	path, err := Backup(context.Background(), BackupOptions{
		DatabaseURL: testURL, Dir: dir, Label: LabelDaily, Tools: pg.tools, Now: at(t0), Record: true,
	})
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	m, err := Verify(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.SchemaVersion != 21 || !strings.Contains(m.PGDumpVersion, "13.23") || m.Counts == nil || m.Counts.Servers != 2 {
		t.Errorf("manifest = %+v", m)
	}
	args, _ := os.ReadFile(filepath.Join(pg.dir, "pg_dump.args"))
	if !strings.Contains(string(args), "--dbname="+podConn) || strings.Contains(string(args), "127.0.0.1") {
		t.Errorf("pg_dump args = %s, want the container's socket", args)
	}
	if pw, _ := os.ReadFile(filepath.Join(pg.dir, "pg_dump.password")); len(pw) != 0 {
		t.Errorf("PGPASSWORD reached the container: %q", pw)
	}
	if rec, _ := os.ReadFile(filepath.Join(pg.dir, "record.args")); !strings.Contains(string(rec), podConn) {
		t.Errorf("freshness record args = %s", rec)
	}
	// dump, list, --version, schema version, counts, record
	if n := pg.execRuns(t); n != 6 {
		t.Errorf("%d tool runs went through kubectl exec, want 6", n)
	}

	pg.setDB(t, "users: alice\nusers: bob\n")
	if _, err := restore(pg, dir, path, nil); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := pg.db(t); got != "users: alice\n" {
		t.Fatalf("db after restore = %q", got)
	}
	if args, _ := os.ReadFile(filepath.Join(pg.dir, "psql.args")); !strings.Contains(string(args), podConn) {
		t.Errorf("replay psql args = %s", args)
	}

	t.Run("a failed replay still rolls back", func(t *testing.T) {
		pg.setDB(t, "current\n")
		pg.flag(t, "restore_fail", "")
		defer os.Remove(filepath.Join(pg.dir, "restore_fail"))
		if _, err := restore(pg, dir, path, func(o *RestoreOptions) { o.SkipSafetyBackup = true }); err == nil || !strings.Contains(err.Error(), "rolled back") {
			t.Fatalf("err = %v", err)
		}
		if got := pg.db(t); got != "current\n" {
			t.Fatalf("db = %q, want it untouched", got)
		}
	})

	t.Run("the ownership hint uses the container's superuser", func(t *testing.T) {
		pg.flag(t, "dump_denied", "")
		defer os.Remove(filepath.Join(pg.dir, "dump_denied"))
		_, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: t.TempDir(), Label: LabelDaily, Tools: pg.tools, Now: at(t0)})
		want := "sudo " + strings.Join(pg.tools.Exec, " ") + " psql -U postgres -d felis -c 'ALTER TABLE servers_preserve OWNER TO felis'"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})
}

func TestVerifyCatchesCorruption(t *testing.T) {
	pg := newFakePG(t, strings.Repeat("row\n", 64))
	dir := t.TempDir()
	path, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: dir, Label: LabelManual, Tools: pg.tools, Now: at(t0)})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	i := strings.Index(string(raw), "PGDMP")
	raw[i+10] ^= 0x20
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(path); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("flipped dump byte: err = %v, want member corrupt", err)
	}

	raw[i+10] ^= 0x20
	raw = append(raw, make([]byte, 512)...)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(path); err == nil || !strings.Contains(err.Error(), ".sha256") {
		t.Fatalf("sidecar mismatch: err = %v", err)
	}

	junk := filepath.Join(dir, "junk.tar")
	if err := os.WriteFile(junk, []byte("not a tar"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(junk); err == nil {
		t.Fatal("junk verified")
	}
}

func TestVerifyRejectsUnlistedMember(t *testing.T) {
	pg := newFakePG(t, "x\n")
	dir := t.TempDir()
	path, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: dir, Label: LabelManual, Tools: pg.tools, Now: at(t0)})
	if err != nil {
		t.Fatal(err)
	}
	src, _ := os.Open(path)
	defer src.Close()
	out := filepath.Join(dir, "felis-db-20260924T040000Z-manual.tar")
	dst, _ := os.Create(out)
	tr, tw := tar.NewReader(src), tar.NewWriter(dst)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = tw.WriteHeader(h)
		_, _ = io.Copy(tw, tr)
	}
	_ = tw.WriteHeader(&tar.Header{Name: "state/etc/cron.d/evil", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("x"))
	_ = tw.Close()
	_ = dst.Close()
	if _, err := Verify(out); err == nil || !strings.Contains(err.Error(), "not in the manifest") {
		t.Fatalf("err = %v", err)
	}
}

func TestListPruneCheck(t *testing.T) {
	pg := newFakePG(t, "x\n")
	dir := t.TempDir()
	backup := func(label string, when time.Time, keep int) {
		t.Helper()
		if _, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: dir, Label: label, Keep: keep, Tools: pg.tools, Now: at(when)}); err != nil {
			t.Fatal(err)
		}
	}
	backup(LabelManual, t0.Add(-100*time.Hour), 0)
	for i := range 5 {
		backup(LabelDaily, t0.Add(time.Duration(i-5)*24*time.Hour), 3)
	}
	backup(LabelPreMigrate, t0.Add(-time.Hour), 3)

	all, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range all {
		got = append(got, b.Label+"@"+b.Created.Format("0102T15"))
	}
	want := []string{"pre-migrate@0924T02", "daily@0923T03", "daily@0922T03", "daily@0921T03", "manual@0919T23"}
	if !slices.Equal(got, want) {
		t.Fatalf("List = %v, want %v (dailies pruned to 3, others untouched)", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, BundleName(t0.Add(-5*24*time.Hour), LabelDaily)+".sha256")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a pruned bundle's sidecar survived")
	}

	if b, err := Check(dir, 26*time.Hour, t0); err != nil || b.Name != "felis-db-20260923T033000Z-daily.tar" {
		t.Errorf("Check fresh = %v, %v", b, err)
	}
	if b, err := Check(dir, 26*time.Hour, t0.Add(3*time.Hour)); err == nil || b.Name != "felis-db-20260923T033000Z-daily.tar" ||
		err.Error() != "newest daily database backup felis-db-20260923T033000Z-daily.tar is 27h0m old (limit 26h0m0s)" {
		t.Errorf("Check with a fresh pre-migrate bundle over a 27h-old daily one = %v, %v", b, err)
	}
	if _, err := Check(filepath.Join(dir, "none"), time.Hour, t0); err == nil {
		t.Error("Check accepted an empty directory")
	}
	only := t.TempDir()
	if _, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: only, Label: LabelManual, Tools: pg.tools, Now: at(t0), Record: true}); err != nil {
		t.Fatal(err)
	}
	if st := pg.recorded(t); st.Label != LabelManual || !st.DailyAt.IsZero() {
		t.Errorf("record without a daily bundle = %+v", st)
	}
	if _, err := Check(only, 26*time.Hour, t0); err == nil || !strings.HasPrefix(err.Error(), "no daily database backup in "+only) {
		t.Errorf("Check with a fresh manual bundle alone = %v", err)
	}
}

func TestAPostdatedBundleDoesNotPushOutNewerOnes(t *testing.T) {
	pg := newFakePG(t, "x\n")
	dir := t.TempDir()
	takeBackup(t, pg, dir, time.Now().Add(48*time.Hour))
	path, err := Backup(context.Background(), BackupOptions{DatabaseURL: testURL, Dir: dir, Label: LabelManual, Keep: 1, Tools: pg.tools})
	if err != nil {
		t.Fatal(err)
	}
	all, err := List(dir)
	if err != nil || len(all) != 1 || all[0].Path != path {
		t.Fatalf("bundles left = %+v, %v; want only the one just taken, %s", all, err, path)
	}
}

func TestParseConnStripsPassword(t *testing.T) {
	c, err := parseConn(testURL)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.uri, "s3cret") || c.password != "s3cret-pw" {
		t.Fatalf("conn = %+v", c)
	}
	if !strings.Contains(c.uri, "sslmode=disable") || !strings.HasPrefix(c.uri, "postgres://felis@127.0.0.1:5432/felis") {
		t.Fatalf("uri = %s", c.uri)
	}
	if _, err := parseConn("postgres://127.0.0.1/"); err == nil {
		t.Fatal("URL without a database accepted")
	}
}

func TestDelete(t *testing.T) {
	dir := t.TempDir()
	newest := BundleName(t0.Add(48*time.Hour), LabelDaily)
	older := BundleName(t0, LabelManual)
	for _, name := range []string{newest, older} {
		for _, path := range []string{name, name + sumExt} {
			if err := os.WriteFile(filepath.Join(dir, path), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := Delete(dir, newest); !errors.Is(err, ErrNewestBundle) {
		t.Fatalf("delete newest = %v, want ErrNewestBundle", err)
	}
	for _, bad := range []string{"../" + older, "felis-db-oops.tar", "secrets.env"} {
		if err := Delete(dir, bad); err == nil {
			t.Fatalf("delete %q succeeded", bad)
		}
	}
	if err := Delete(dir, BundleName(t0.Add(time.Hour), LabelManual)); err == nil {
		t.Fatal("deleting a missing bundle succeeded")
	}
	if err := Delete(dir, older); err != nil {
		t.Fatalf("delete older: %v", err)
	}
	for _, path := range []string{older, older + sumExt} {
		if _, err := os.Stat(filepath.Join(dir, path)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still there: %v", path, err)
		}
	}
	if all, err := List(dir); err != nil || len(all) != 1 || all[0].Name != newest {
		t.Fatalf("after delete: %+v %v", all, err)
	}
}
