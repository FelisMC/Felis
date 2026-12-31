package backup_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"felis.lolicon.best/internal/backup"
)

func staticResolver(paths map[string]string) backup.PVCResolver {
	return func(pvc string) (string, error) {
		if p, ok := paths[pvc]; ok {
			return p, nil
		}
		return "", errors.New("unknown pvc " + pvc)
	}
}

// writeTree creates files (path->content) under root.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o640); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}

func TestTarLocalRoundTrip(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	backupRoot := t.TempDir()

	want := map[string]string{
		"level.dat":           "world-seed-and-spawn",
		"region/r.0.0.mca":    "chunk-bytes-aaaa",
		"data/scoreboard.dat": "{}",
		"playerdata/uuid.dat": "player-state",
	}
	writeTree(t, src, want)
	links := map[string]string{"current": "region", "data/spawn": "../level.dat", "zoneinfo": "/usr/share/zoneinfo", "gone": "nowhere"}
	for rel, target := range links {
		if err := os.Symlink(target, filepath.Join(src, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	writeTree(t, dst, map[string]string{"current/stale.dat": "from before the restore"})

	archiver := &backup.TarLocal{
		BackupRoot: backupRoot,
		Resolve: staticResolver(map[string]string{
			"src-pvc": src,
			"dst-pvc": dst,
		}),
	}
	ctx := context.Background()

	a, err := archiver.Archive(ctx, "survival", "src-pvc")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	ref, size := a.Ref, a.Size
	if size <= 0 {
		t.Errorf("archive size = %d, want > 0", size)
	}
	if _, err := os.Stat(string(ref)); err != nil {
		t.Fatalf("archive file missing: %v", err)
	}

	if err := archiver.Restore(ctx, ref, "dst-pvc"); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	for rel, content := range want {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("restored file %s missing: %v", rel, err)
			continue
		}
		if string(got) != content {
			t.Errorf("restored %s = %q, want %q", rel, got, content)
		}
	}
	for rel, target := range links {
		if got, err := os.Readlink(filepath.Join(dst, filepath.FromSlash(rel))); err != nil || got != target {
			t.Errorf("restored link %s = %q, %v, want %q", rel, got, err, target)
		}
	}

	if err := archiver.Delete(ctx, ref); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(string(ref)); !os.IsNotExist(err) {
		t.Errorf("archive still present after Delete: %v", err)
	}
	// Delete of an already-gone archive is a no-op.
	if err := archiver.Delete(ctx, ref); err != nil {
		t.Errorf("second Delete should be a no-op, got %v", err)
	}
}

func TestTarLocalRestoreReplacesTarget(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	backupRoot := t.TempDir()

	archived := map[string]string{
		"level.dat":           "new-seed",
		"region/r.0.0.mca":    "good-chunk-00",
		"region/nested/a.mca": "good-chunk-nested",
		"playerdata/uuid.dat": "player-state",
	}
	writeTree(t, src, archived)

	writeTree(t, dst, map[string]string{
		"level.dat":         "OLD-seed-overwrite-me",
		"region/r.9.9.mca":  "griefer-chunk-must-vanish",
		"oldworld/junk.dat": "whole-stale-dir-must-vanish",
	})
	// A pre-existing lost+found with content the prune must never touch.
	if err := os.MkdirAll(filepath.Join(dst, "lost+found"), 0o700); err != nil {
		t.Fatalf("mkdir lost+found: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dst, "lost+found", "0001"), []byte("fsck-recovered"), 0o600); err != nil {
		t.Fatalf("seed lost+found: %v", err)
	}

	archiver := &backup.TarLocal{
		BackupRoot: backupRoot,
		Resolve: staticResolver(map[string]string{
			"src-pvc": src,
			"dst-pvc": dst,
		}),
	}
	ctx := context.Background()

	a, err := archiver.Archive(ctx, "survival", "src-pvc")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	ref := a.Ref
	if err := archiver.Restore(ctx, ref, "dst-pvc"); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	for rel, want := range archived {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("archive file %s missing after restore: %v", rel, err)
			continue
		}
		if string(got) != want {
			t.Errorf("restored %s = %q, want %q", rel, got, want)
		}
	}

	for _, gone := range []string{"region/r.9.9.mca", "oldworld/junk.dat", "oldworld"} {
		if _, err := os.Stat(filepath.Join(dst, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Errorf("stale entry %s survived the restore (err=%v); replace semantics broken", gone, err)
		}
	}

	// (c) lost+found and its contents survive untouched.
	lf, err := os.ReadFile(filepath.Join(dst, "lost+found", "0001"))
	if err != nil {
		t.Errorf("lost+found content was removed: %v", err)
	} else if string(lf) != "fsck-recovered" {
		t.Errorf("lost+found content = %q, want %q", lf, "fsck-recovered")
	}
}

func TestTarLocalRejectsZipSlip(t *testing.T) {
	backupRoot := t.TempDir()
	dst := t.TempDir()
	evil := filepath.Join(backupRoot, "evil.tar.gz")

	f, err := os.Create(evil)
	if err != nil {
		t.Fatalf("create evil archive: %v", err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	body := []byte("pwned")
	if err := tw.WriteHeader(&tar.Header{Name: "../escape.txt", Mode: 0o640, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatalf("write body: %v", err)
	}
	tw.Close()
	gz.Close()
	f.Close()

	archiver := &backup.TarLocal{
		BackupRoot: backupRoot,
		Resolve:    staticResolver(map[string]string{"dst-pvc": dst}),
	}
	if err := archiver.Restore(context.Background(), backup.ArchiveRef(evil), "dst-pvc"); err == nil {
		t.Fatal("Restore must reject a path-traversal archive")
	}
	// Ensure nothing was written outside the target.
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "escape.txt")); !os.IsNotExist(err) {
		t.Errorf("zip-slip wrote outside target: %v", err)
	}
}

func TestTarLocalArchiveIsDurableAndChecksummed(t *testing.T) {
	src, backupRoot := t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{"level.dat": "seed", "region/r.0.0.mca": "chunk"})
	archiver := &backup.TarLocal{BackupRoot: backupRoot, Resolve: staticResolver(map[string]string{"src": src})}
	ctx := context.Background()

	a, err := archiver.Archive(ctx, "survival", "src")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	ents, err := os.ReadDir(backupRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || filepath.Join(backupRoot, ents[0].Name()) != string(a.Ref) {
		t.Fatalf("backup root holds %v, want only %s", ents, a.Ref)
	}
	body, err := os.ReadFile(string(a.Ref))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if a.SHA256 != hex.EncodeToString(sum[:]) || a.Size != int64(len(body)) {
		t.Errorf("Archived = %+v, want sha256 %x size %d", a, sum, len(body))
	}
	got, err := archiver.Verify(ctx, a.Ref, a.SHA256)
	if err != nil || got != a.SHA256 {
		t.Errorf("Verify = %q, %v; want %q, nil", got, err, a.SHA256)
	}
	// With no digest recorded, Verify still reads it through and reports one.
	if got, err := archiver.Verify(ctx, a.Ref, ""); err != nil || got != a.SHA256 {
		t.Errorf("Verify without a digest = %q, %v", got, err)
	}
}

func TestTarLocalFailedArchiveLeavesNothing(t *testing.T) {
	src, backupRoot := t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{"level.dat": "seed"})
	archiver := &backup.TarLocal{BackupRoot: backupRoot, Resolve: staticResolver(map[string]string{"src": src})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := archiver.Archive(ctx, "survival", "src"); err == nil {
		t.Fatal("Archive with a cancelled context succeeded")
	}
	if ents, _ := os.ReadDir(backupRoot); len(ents) != 0 {
		t.Errorf("failed Archive left %v behind", ents)
	}
}

func TestTarLocalArchiveStopsAtTheReserve(t *testing.T) {
	src, backupRoot := t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{"level.dat": "seed"})
	archiver := &backup.TarLocal{BackupRoot: backupRoot, Resolve: staticResolver(map[string]string{"src": src}), MinFree: 1}
	if _, err := archiver.Archive(context.Background(), "survival", "src"); !errors.Is(err, backup.ErrNoRoom) {
		t.Fatalf("Archive on a disk without room = %v, want ErrNoRoom", err)
	}
	if ents, _ := os.ReadDir(backupRoot); len(ents) != 0 {
		t.Errorf("the stopped archive left %v on the full disk", ents)
	}
}

// damage rewrites the archive at ref with f applied to its bytes.
func damage(t *testing.T, ref backup.ArchiveRef, f func([]byte) []byte) {
	t.Helper()
	b, err := os.ReadFile(string(ref))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(string(ref), f(b), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTarLocalVerifyFindsCorruption(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string]string{"level.dat": "seed", "region/r.0.0.mca": string(make([]byte, 64<<10))})
	ctx := context.Background()
	fresh := func(t *testing.T) (*backup.TarLocal, backup.Archived) {
		archiver := &backup.TarLocal{BackupRoot: t.TempDir(), Resolve: staticResolver(map[string]string{"src": src})}
		a, err := archiver.Archive(ctx, "survival", "src")
		if err != nil {
			t.Fatalf("Archive: %v", err)
		}
		return archiver, a
	}
	cases := map[string]struct {
		change func(*testing.T, backup.Archived)
		want   func(backup.Archived) string
	}{
		"flipped byte": {
			change: func(t *testing.T, a backup.Archived) {
				damage(t, a.Ref, func(b []byte) []byte { b[len(b)/2] ^= 0xff; return b })
			},
			want: func(a backup.Archived) string { return "" },
		},
		"truncated": {
			change: func(t *testing.T, a backup.Archived) {
				damage(t, a.Ref, func(b []byte) []byte { return b[:len(b)-9] })
			},
			want: func(a backup.Archived) string { return "" },
		},
		"digest mismatch": {
			change: func(*testing.T, backup.Archived) {},
			want:   func(backup.Archived) string { return hex.EncodeToString(make([]byte, 32)) },
		},
		"missing": {
			change: func(t *testing.T, a backup.Archived) {
				if err := os.Remove(string(a.Ref)); err != nil {
					t.Fatal(err)
				}
			},
			want: func(a backup.Archived) string { return a.SHA256 },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			archiver, a := fresh(t)
			tc.change(t, a)
			if _, err := archiver.Verify(ctx, a.Ref, tc.want(a)); !errors.Is(err, backup.ErrCorrupt) {
				t.Errorf("Verify = %v, want ErrCorrupt", err)
			}
		})
	}
}

func TestAnUnreadableArchiveIsNotReportedAsCorrupt(t *testing.T) {
	root := t.TempDir()
	// A directory opens but every read from it fails.
	ref := backup.ArchiveRef(filepath.Join(root, "survival.tar.gz"))
	if err := os.Mkdir(string(ref), 0o750); err != nil {
		t.Fatal(err)
	}
	_, err := (&backup.TarLocal{BackupRoot: root}).Verify(context.Background(), ref, "")
	if err == nil || errors.Is(err, backup.ErrCorrupt) {
		t.Fatalf("Verify of an archive that cannot be read = %v, want an error other than ErrCorrupt", err)
	}
}

func TestTarLocalRestoreRefusesCorruptArchive(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{"level.dat": "archived", "region/r.0.0.mca": string(make([]byte, 64<<10))})
	writeTree(t, dst, map[string]string{"level.dat": "live"})
	archiver := &backup.TarLocal{BackupRoot: t.TempDir(), Resolve: staticResolver(map[string]string{"src": src, "dst": dst})}
	ctx := context.Background()
	a, err := archiver.Archive(ctx, "survival", "src")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	damage(t, a.Ref, func(b []byte) []byte { return b[:len(b)-9] })
	if err := archiver.Restore(ctx, a.Ref, "dst"); !errors.Is(err, backup.ErrCorrupt) {
		t.Fatalf("Restore = %v, want ErrCorrupt", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "level.dat"))
	if err != nil || string(got) != "live" {
		t.Errorf("world changed by a refused restore: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "region")); !os.IsNotExist(err) {
		t.Errorf("refused restore extracted entries: %v", err)
	}
}

func TestTarLocalSweep(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	ancient, old, recent := now.Add(-100*24*time.Hour), now.Add(-7*time.Hour), now.Add(-time.Minute)
	files := map[string]time.Time{
		".survival-100.tar.gz.partial": old,
		".survival-200.tar.gz.partial": recent,
		"survival-300.tar.gz":          ancient, // orphan past the cutoff
		"survival-310.tar.gz":          old,     // orphan, kept and reported
		"survival-400.tar.gz":          ancient, // claimed
		"survival-500.tar.gz":          recent,  // may be about to be claimed
		"notes.txt":                    ancient,
		"felis.dump":                   ancient,
	}
	for name, at := range files {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte("xyz"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	archiver := &backup.TarLocal{BackupRoot: root}
	live := func(ref backup.ArchiveRef) bool {
		return ref == backup.ArchiveRef(filepath.Join(root, "survival-400.tar.gz"))
	}
	got, err := archiver.Sweep(context.Background(), live, now.Add(-6*time.Hour), now.Add(-90*24*time.Hour))
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	sort.Strings(got.Removed)
	want := backup.Swept{
		Removed:     []string{filepath.Join(root, ".survival-100.tar.gz.partial"), filepath.Join(root, "survival-300.tar.gz")},
		Orphans:     []string{filepath.Join(root, "survival-310.tar.gz")},
		OrphanBytes: 3,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Sweep = %+v, want %+v", got, want)
	}
	ents, _ := os.ReadDir(root)
	if len(ents) != len(files)-2 {
		t.Errorf("%d files left, want %d", len(ents), len(files)-2)
	}
	// A store that does not exist yet has nothing to sweep.
	if _, err := (&backup.TarLocal{BackupRoot: filepath.Join(root, "absent")}).Sweep(context.Background(), live, now, now); err != nil {
		t.Errorf("Sweep of a missing root: %v", err)
	}
}

func TestTarLocalRestoreReplacesPreexistingSymlinks(t *testing.T) {
	src, dst, backupRoot, outside := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{
		"level.dat":        "restored-seed",
		"region/r.0.0.mca": "restored-chunk",
	})
	if err := os.Chmod(filepath.Join(src, "level.dat"), 0o644); err != nil {
		t.Fatal(err)
	}

	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideDir := filepath.Join(outside, "dir")
	if err := os.MkdirAll(outsideDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(dst, "level.dat")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(dst, "region")); err != nil {
		t.Fatal(err)
	}

	archiver := &backup.TarLocal{
		BackupRoot: backupRoot,
		Resolve:    staticResolver(map[string]string{"src": src, "dst": dst}),
	}
	ctx := context.Background()
	a, err := archiver.Archive(ctx, "survival", "src")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	if err := archiver.Restore(ctx, a.Ref, "dst"); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	gotOutside, err := os.ReadFile(outsideFile)
	if err != nil || string(gotOutside) != "untouched" {
		t.Fatalf("outside file modified through symlink: %q, %v", gotOutside, err)
	}
	info, err := os.Lstat(outsideFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("outside file mode changed: %v, %v", info.Mode(), err)
	}
	if ents, err := os.ReadDir(outsideDir); err != nil || len(ents) != 0 {
		t.Fatalf("outside dir written through symlink: %v, %v", ents, err)
	}

	lstatFile, err := os.Lstat(filepath.Join(dst, "level.dat"))
	if err != nil || !lstatFile.Mode().IsRegular() {
		t.Fatalf("dst/level.dat not replaced with regular file: %v, %v", lstatFile, err)
	}
	gotRestored, err := os.ReadFile(filepath.Join(dst, "region", "r.0.0.mca"))
	if err != nil || string(gotRestored) != "restored-chunk" {
		t.Fatalf("restored chunk = %q, %v", gotRestored, err)
	}
}

func TestTarLocalKeepsNamesByteForByte(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	want := map[string]string{
		"notes":                       "a file named notes",
		"notes\\x.txt":                "a backslash belongs to the name",
		"\xb2\xe5\xbc\xfe/\xb5\xd8.m": "folder and file named in GBK",
	}
	for rel := range want {
		probe := filepath.Join(t.TempDir(), filepath.Base(rel))
		if err := os.WriteFile(probe, nil, 0o600); err != nil {
			t.Skipf("this filesystem refuses the name %q: %v", rel, err)
		}
	}
	writeTree(t, src, want)
	archiver := &backup.TarLocal{
		BackupRoot: t.TempDir(),
		Resolve:    staticResolver(map[string]string{"src": src, "dst": dst}),
	}
	ctx := context.Background()
	a, err := archiver.Archive(ctx, "survival", "src")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	if err := archiver.Restore(ctx, a.Ref, "dst"); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	for rel, content := range want {
		if got, err := os.ReadFile(filepath.Join(dst, rel)); err != nil || string(got) != content {
			t.Errorf("restored %q = (%q, %v), want %q", rel, got, err, content)
		}
	}
	if ents, err := os.ReadDir(dst); err != nil || len(ents) != len(want) {
		t.Errorf("restored root = (%v, %v), want %d entries", ents, err, len(want))
	}
}

func TestTarLocalHalfRestoredWorldStaysMarked(t *testing.T) {
	src, dst, backupRoot := t.TempDir(), t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{"level.dat": "new", "region/r.0.0.mca": "new-chunk"})
	writeTree(t, dst, map[string]string{"level.dat": "old", "region/r.0.0.mca": "old-chunk"})
	archiver := &backup.TarLocal{
		BackupRoot: backupRoot,
		Resolve:    staticResolver(map[string]string{"src": src, "dst": dst}),
	}
	ctx := context.Background()
	a, err := archiver.Archive(ctx, "survival", "src")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	marker := filepath.Join(dst, backup.IncompleteRestoreMarker)

	interrupted := &backup.TarLocal{BackupRoot: backupRoot, Resolve: archiver.Resolve, Own: func(_ *os.Root, name string, _, _ int) error {
		if filepath.Base(name) == "r.0.0.mca" {
			return errors.New("disk gave out")
		}
		return nil
	}}
	if err := interrupted.Restore(ctx, a.Ref, "dst"); err == nil {
		t.Fatal("interrupted restore reported success")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("half-restored world carries no marker: %v", err)
	}

	if err := archiver.Restore(ctx, a.Ref, "dst"); err != nil {
		t.Fatalf("second Restore: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker survived a finished restore: %v", err)
	}

	writeTree(t, src, map[string]string{backup.IncompleteRestoreMarker: ""})
	mixed, err := archiver.Archive(ctx, "survival", "src")
	if err != nil {
		t.Fatalf("Archive of a half-restored world: %v", err)
	}
	if err := archiver.Restore(ctx, mixed.Ref, "dst"); err != nil {
		t.Fatalf("Restore of its archive: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the world restored from a half-restored one looks complete: %v", err)
	}
}

func TestTarLocalWorldThatReadsBackWrongStaysMarked(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{"level.dat": "new", "region/r.0.0.mca": "new-chunk"})
	altered := true
	archiver := &backup.TarLocal{
		BackupRoot: t.TempDir(),
		Resolve:    staticResolver(map[string]string{"src": src, "dst": dst}),
		ReadBack:   true,
		Own: func(root *os.Root, name string, _, _ int) error {
			if !altered || filepath.Base(name) != "r.0.0.mca" {
				return nil
			}
			return root.WriteFile(name, []byte("bad-chunk"), 0o600)
		},
	}
	ctx := context.Background()
	a, err := archiver.Archive(ctx, "survival", "src")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	marker := filepath.Join(dst, backup.IncompleteRestoreMarker)
	if err := archiver.Restore(ctx, a.Ref, "dst"); err == nil {
		t.Fatal("a world that differs from its archive was reported as restored")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("a world that differs from its archive carries no marker: %v", err)
	}

	altered = false
	if err := archiver.Restore(ctx, a.Ref, "dst"); err != nil {
		t.Fatalf("second Restore: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker survived a verified restore: %v", err)
	}
}

func TestTarLocalRestoreRejectsOversizedDecompression(t *testing.T) {
	src, dst, backupRoot := t.TempDir(), t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{"region/big.mca": string(make([]byte, 4096))})
	writeTree(t, dst, map[string]string{"level.dat": "live"})

	archiver := &backup.TarLocal{
		BackupRoot: backupRoot,
		Resolve:    staticResolver(map[string]string{"src": src, "dst": dst}),
	}
	ctx := context.Background()
	a, err := archiver.Archive(ctx, "survival", "src")
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}

	limited := &backup.TarLocal{
		BackupRoot:      backupRoot,
		Resolve:         archiver.Resolve,
		MaxRestoreBytes: 1024,
	}
	if _, err := limited.Verify(ctx, a.Ref, a.SHA256); !errors.Is(err, backup.ErrCorrupt) {
		t.Fatalf("Verify = %v, want ErrCorrupt", err)
	}
	if err := limited.Restore(ctx, a.Ref, "dst"); !errors.Is(err, backup.ErrCorrupt) {
		t.Fatalf("Restore = %v, want ErrCorrupt", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "level.dat"))
	if err != nil || string(got) != "live" {
		t.Fatalf("target modified after rejected restore: %q, %v", got, err)
	}
}
