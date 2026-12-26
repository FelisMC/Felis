package offsite

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newUploadsSyncer(t *testing.T) (*Syncer, *memBucket, *time.Time, string) {
	t.Helper()
	dir := t.TempDir()
	b := newMemBucket()
	clock := now
	return &Syncer{
		Bucket: b, Catalog: &fakeCatalog{}, Key: testKey(t), UploadsDir: dir,
		Now: func() time.Time { return clock },
	}, b, &clock, dir
}

func putContext(t *testing.T, dir, id string, data []byte, mtime time.Time) {
	t.Helper()
	sub := filepath.Join(dir, id)
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(sub, UploadContextFile)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func runSync(t *testing.T, s *Syncer) Result {
	t.Helper()
	res, err := s.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v (%v)", err, res.Errors)
	}
	return res
}

func TestSyncUploadsCopiesContexts(t *testing.T) {
	s, b, _, dir := newUploadsSyncer(t)
	pack := bytes.Repeat([]byte("modpack"), 5000)
	putContext(t, dir, "sub-aaa", pack, now.Add(-time.Hour))
	putContext(t, dir, "sub-bbb", pack, now.Add(-time.Hour))
	putContext(t, dir, "sub-ccc", []byte("another pack"), now.Add(-time.Hour))
	if err := os.MkdirAll(filepath.Join(dir, "sub-writing"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "lost+found"), 0o755); err != nil {
		t.Fatal(err)
	}

	res := runSync(t, s)
	if res.Uploads != 3 || res.UploadsUploaded != 2 {
		t.Fatalf("uploads=%d uploaded=%d, want 3 contexts in 2 objects", res.Uploads, res.UploadsUploaded)
	}
	if got := keysUnder(b, uploadBlobsDir); len(got) != 2 {
		t.Fatalf("blobs %v, want 2", got)
	}
	if got := keysUnder(b, uploadIndexDir); len(got) != 1 {
		t.Fatalf("index versions %v, want 1", got)
	}
	x, err := UploadIndexes.Load(context.Background(), b, s.Key, res.UploadIndex)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Contexts) != 3 || x.Contexts["sub-aaa"].Digest != x.Contexts["sub-bbb"].Digest {
		t.Fatalf("index %+v", x.Contexts)
	}

	puts := b.puts
	res = runSync(t, s)
	if b.puts != puts || res.UploadsUploaded != 0 {
		t.Fatalf("second run put %d objects, uploaded %d; want nothing", b.puts-puts, res.UploadsUploaded)
	}
}

func TestSyncUploadsEmptyVolumeKeepsCopies(t *testing.T) {
	s, b, clock, dir := newUploadsSyncer(t)
	putContext(t, dir, "sub-aaa", []byte("pack a"), now.Add(-time.Hour))
	putContext(t, dir, "sub-bbb", []byte("pack b"), now.Add(-time.Hour))
	first := runSync(t, s).UploadIndex

	for _, id := range []string{"sub-aaa", "sub-bbb"} {
		if err := os.RemoveAll(filepath.Join(dir, id)); err != nil {
			t.Fatal(err)
		}
	}
	*clock = clock.Add(time.Hour)
	res := runSync(t, s)
	if res.Uploads != 0 || res.UploadObjectsPruned != 0 {
		t.Fatalf("empty volume: uploads=%d pruned=%d", res.Uploads, res.UploadObjectsPruned)
	}
	if got := keysUnder(b, uploadBlobsDir); len(got) != 2 {
		t.Fatalf("blobs %v, want both kept", got)
	}
	ctx := context.Background()
	if _, _, err := UploadIndexes.Choose(ctx, b, s.Key, ""); err == nil || !strings.Contains(err.Error(), first) {
		t.Fatalf("choosing the empty newest version: %v, want a refusal naming %s", err, first)
	}
	stamp, x, err := UploadIndexes.Choose(ctx, b, s.Key, first)
	if err != nil || stamp != first || len(x.Contexts) != 2 {
		t.Fatalf("choose %s: %s %v %v", first, stamp, x, err)
	}

	*clock = clock.Add(IndexHistory + time.Hour)
	res = runSync(t, s)
	if got := keysUnder(b, uploadBlobsDir); len(got) != 0 {
		t.Fatalf("blobs %v after the history, want none", got)
	}
	if got := keysUnder(b, uploadIndexDir); len(got) != 1 {
		t.Fatalf("index versions %v after the history, want the newest only", got)
	}
	if res.UploadObjectsPruned != 3 {
		t.Fatalf("pruned %d, want the old version and its 2 contexts", res.UploadObjectsPruned)
	}
}

func TestSyncUploadsReplacesTheOnlyIndexOnceDamaged(t *testing.T) {
	for _, filled := range []bool{true, false} {
		t.Run(fmt.Sprintf("filled=%v", filled), func(t *testing.T) {
			s, b, clock, dir := newUploadsSyncer(t)
			if filled {
				putContext(t, dir, "sub-aaa", []byte("pack a"), now.Add(-time.Hour))
			}
			raw := b.objs[UploadIndexes.key(runSync(t, s).UploadIndex)]
			raw[len(raw)-1] ^= 1
			listed := keysUnder(b, uploadBlobsDir)

			if err := os.RemoveAll(filepath.Join(dir, "sub-aaa")); err != nil {
				t.Fatal(err)
			}
			putContext(t, dir, "sub-bbb", []byte("pack b"), now)
			*clock = clock.Add(time.Hour)
			if _, err := s.Run(context.Background()); err == nil {
				t.Fatal("Run did not report the damaged index")
			}
			*clock = clock.Add(time.Hour)
			res := runSync(t, s)
			x, err := UploadIndexes.Load(context.Background(), b, s.Key, res.UploadIndex)
			if err != nil || !slices.Equal(slices.Collect(maps.Keys(x.Contexts)), []string{"sub-bbb"}) {
				t.Fatalf("newest index = %+v, %v; want sub-bbb", x, err)
			}
			for _, key := range listed {
				if _, ok := b.objs[key]; !ok {
					t.Errorf("%s, which the damaged version lists, was pruned", key)
				}
			}
		})
	}
}

func TestForBundleHoldsWhatItsDatabaseLists(t *testing.T) {
	ctx := context.Background()
	s, b, clock, dir := newUploadsSyncer(t)
	putContext(t, dir, "sub-aaa", []byte("pack a"), now.Add(-time.Hour))
	first := runSync(t, s).UploadIndex
	if err := os.RemoveAll(filepath.Join(dir, "sub-aaa")); err != nil {
		t.Fatal(err)
	}
	*clock = now.Add(time.Hour)
	runSync(t, s)
	putContext(t, dir, "sub-ccc", []byte("pack c"), now)
	*clock = now.Add(2 * time.Hour)
	runSync(t, s)

	check := func(name string, taken time.Time, unread int, want ...string) {
		t.Helper()
		x, lost, err := UploadIndexes.ForBundle(ctx, b, s.Key, taken)
		if err != nil || len(lost) != unread {
			t.Fatalf("%s: unread versions %v, %v; want %d", name, lost, err, unread)
		}
		if got := slices.Sorted(maps.Keys(x.Contexts)); !slices.Equal(got, want) {
			t.Errorf("%s: uploads = %v, want %v", name, got, want)
		}
	}
	check("bundle from before the volume was emptied", now.Add(30*time.Minute), 0, "sub-aaa", "sub-ccc")
	check("bundle of the emptied volume", now.Add(90*time.Minute), 0, "sub-ccc")
	check("bundle older than every version", now.Add(-time.Hour), 0, "sub-aaa", "sub-ccc")
	b.objs[UploadIndexes.key(first)] = []byte("damaged")
	check("damaged version", now.Add(30*time.Minute), 1, "sub-ccc")
}

func TestFetchUploadsRestores(t *testing.T) {
	s, b, _, dir := newUploadsSyncer(t)
	a, c := bytes.Repeat([]byte("a"), 70000), []byte("pack c")
	putContext(t, dir, "sub-aaa", a, now.Add(-time.Hour))
	putContext(t, dir, "sub-ccc", c, now.Add(-time.Hour))
	stamp := runSync(t, s).UploadIndex

	ctx := context.Background()
	x, err := UploadIndexes.Load(ctx, b, s.Key, stamp)
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	res, err := FetchUploads(ctx, b, s.Key, x, target, -1, -1, nil)
	if err != nil || res.Written != 2 || res.Bytes != int64(len(a)+len(c)) {
		t.Fatalf("fetch: %+v %v", res, err)
	}
	for id, want := range map[string][]byte{"sub-aaa": a, "sub-ccc": c} {
		got, err := os.ReadFile(filepath.Join(target, id, UploadContextFile))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s restored as %d bytes (%v)", id, len(got), err)
		}
	}

	if err := os.WriteFile(filepath.Join(target, "sub-ccc", UploadContextFile), []byte("pack X"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = FetchUploads(ctx, b, s.Key, x, target, -1, -1, nil)
	if err != nil || res.Written != 1 || res.Present != 1 {
		t.Fatalf("second fetch: %+v %v, want the damaged one rewritten", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "sub-ccc", UploadContextFile)); !bytes.Equal(got, c) {
		t.Fatalf("sub-ccc is %q after the second fetch", got)
	}
	leftovers, _ := filepath.Glob(filepath.Join(target, "*", "*.restore"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}
