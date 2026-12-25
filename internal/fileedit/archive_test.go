package fileedit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tarFixture(t *testing.T, name, body string, kind byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	h := &tar.Header{Name: name, Typeflag: kind, Mode: 0644}
	if kind == tar.TypeReg {
		h.Size = int64(len(body))
	}
	if kind == tar.TypeSymlink || kind == tar.TypeLink {
		h.Linkname = "/outside"
	}
	if err := w.WriteHeader(h); err != nil {
		t.Fatal(err)
	}
	if h.Size > 0 {
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestTarExtractionUsesArchiveGuards(t *testing.T) {
	for _, suffix := range []string{".tar", ".tar.gz", ".tgz"} {
		t.Run(suffix, func(t *testing.T) {
			root := t.TempDir()
			body := tarFixture(t, "folder/config.txt", "hello", tar.TypeReg)
			if suffix != ".tar" {
				var out bytes.Buffer
				compressed := gzip.NewWriter(&out)
				if _, err := compressed.Write(body); err != nil {
					t.Fatal(err)
				}
				if err := compressed.Close(); err != nil {
					t.Fatal(err)
				}
				body = out.Bytes()
			}
			if err := os.WriteFile(filepath.Join(root, "pack"+suffix), body, 0644); err != nil {
				t.Fatal(err)
			}
			result, err := Execute(root, Request{Op: OpUnzip, Path: "pack" + suffix})
			if err != nil || result.Code != "" || result.Files != 1 {
				t.Fatalf("extract: %+v %v", result, err)
			}
			got, err := os.ReadFile(filepath.Join(root, "folder/config.txt"))
			if err != nil || string(got) != "hello" {
				t.Fatalf("extracted bytes: %q %v", got, err)
			}
		})
	}
	for _, test := range []struct {
		name string
		kind byte
		code string
	}{
		{"../escape", tar.TypeReg, CodeArchiveUnsafe}, {"linked", tar.TypeSymlink, CodeArchiveSymlink}, {"hardlinked", tar.TypeLink, CodeArchiveSymlink},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "pack.tar"), tarFixture(t, test.name, "bad", test.kind), 0644); err != nil {
				t.Fatal(err)
			}
			result, err := Execute(root, Request{Op: OpUnzip, Path: "pack.tar"})
			if err != nil || result.Code != test.code {
				t.Fatalf("archive guard: %+v %v", result, err)
			}
		})
	}
}

func TestArchiveSweepPreservesActiveStaging(t *testing.T) {
	root := t.TempDir()
	recent, old := ".felis-unzip-111111111111", ".felis-unzip-222222222222"
	for _, name := range []string{recent, old} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(root, old), past, past); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	SweepStaging(r, ".")
	if _, err := os.Stat(filepath.Join(root, recent)); err != nil {
		t.Fatal("a running operation's staging was removed", err)
	}
	if _, err := os.Stat(filepath.Join(root, old)); !os.IsNotExist(err) {
		t.Fatal("expired staging was retained", err)
	}
}

func TestTarGzipChecksumFailureLeavesOriginalUnchanged(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	if _, err := compressed.Write(tarFixture(t, "config.txt", "new", tar.TypeReg)); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	body := out.Bytes()
	body[len(body)-8] ^= 0xff
	if err := os.WriteFile(filepath.Join(root, "pack.tgz"), body, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.txt"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	res, err := Execute(root, Request{Op: OpUnzip, Path: "pack.tgz", Overwrite: true})
	if err != nil || res.Code != CodeArchiveInvalid {
		t.Fatalf("corrupt gzip: %+v %v", res, err)
	}
	unchanged, err := os.ReadFile(filepath.Join(root, "config.txt"))
	if err != nil || string(unchanged) != "old" {
		t.Fatalf("original changed: %q %v", unchanged, err)
	}
}

func TestSweepBringsFilesOfADeadOperationBackIntoView(t *testing.T) {
	for held, shown := range map[string]string{
		".felis-unzip-333333333333/old/existing.txt": "file-recovery-333333333333/previous/existing.txt",
		".felis-move-444444444444/new/moved.txt":     "move-recovery-444444444444/moved.txt",
		".felis-move-555555555555/old/existing.txt":  "move-recovery-555555555555/previous/existing.txt",
	} {
		t.Run(held, func(t *testing.T) {
			root := t.TempDir()
			putTransferFile(t, root, held, "only copy")
			staging, _, _ := strings.Cut(held, "/")
			past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
			if err := os.Chtimes(filepath.Join(root, staging), past, past); err != nil {
				t.Fatal(err)
			}
			r, err := os.OpenRoot(root)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			SweepStaging(r, ".")
			res, err := Execute(root, Request{Op: OpRead, Path: shown})
			if err != nil || res.Code != "" || string(res.Content) != "only copy" {
				t.Fatalf("read %s after the sweep: %+v %v", shown, res, err)
			}
		})
	}
}

func TestScanFindsTheFolderOfADeadOperationForTheSweep(t *testing.T) {
	root := t.TempDir()
	putTransferFile(t, root, "world/.felis-move-444444444444/new/moved.txt", "only copy")
	putTransferFile(t, root, "world/.felis-edit-111111111111", "partial")
	putTransferFile(t, root, "plugins/.felis-unzip-222222222222/new/running.txt", "running")
	past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range []string{"world/.felis-move-444444444444", "world/.felis-edit-111111111111"} {
		if err := os.Chtimes(filepath.Join(root, name), past, past); err != nil {
			t.Fatal(err)
		}
	}
	scan, err := Execute(root, Request{Op: OpDiskUsage})
	if err != nil || scan.Code != "" || len(scan.Leftovers) != 1 || scan.Leftovers[0] != "world" {
		t.Fatalf("scan: %+v %v", scan, err)
	}
	if res, err := Execute(root, Request{Op: OpSweep, Paths: scan.Leftovers}); err != nil || res.Code != "" {
		t.Fatalf("sweep: %+v %v", res, err)
	}
	res, err := Execute(root, Request{Op: OpRead, Path: "world/move-recovery-444444444444/moved.txt"})
	if err != nil || res.Code != "" || string(res.Content) != "only copy" {
		t.Fatalf("read the moved file after the sweep: %+v %v", res, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "world/.felis-edit-111111111111")); !os.IsNotExist(err) {
		t.Fatalf("the partial file is still there: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "plugins/.felis-unzip-222222222222/new/running.txt")); err != nil {
		t.Fatalf("a running operation lost its files: %v", err)
	}
}

func TestDeletingAListedNameLeavesItsLookalike(t *testing.T) {
	root := t.TempDir()
	putTransferFile(t, root, "\xb4\xe6.txt", "remove")
	putTransferFile(t, root, "\xb5\xb5.txt", "keep")
	putTransferFile(t, root, "\uFFFDb4\uFFFDe6.txt", "keep")
	res, err := Execute(root, Request{Op: OpList})
	if err != nil || res.Code != "" || len(res.Entries) != 3 {
		t.Fatalf("list: %+v %v", res, err)
	}
	for _, e := range res.Entries {
		if e.Size != int64(len("remove")) {
			continue
		}
		if res, err := Execute(root, Request{Op: OpDelete, Path: e.Name}); err != nil || res.Code != "" {
			t.Fatalf("delete %q: %+v %v", e.Name, res, err)
		}
	}
	left, err := os.ReadDir(root)
	if err != nil || len(left) != 2 {
		t.Fatalf("files after the deletion: %v %v", left, err)
	}
	for _, e := range left {
		if got := mustRead(t, filepath.Join(root, e.Name())); got != "keep" {
			t.Errorf("%q holds %q", e.Name(), got)
		}
	}
}
