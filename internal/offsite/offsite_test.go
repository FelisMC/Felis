package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	k, err := ParseKey(NewKey())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

const testObject = "worlds/alpha-1.tar.gz.fenc"

func seal(t *testing.T, plain, key []byte, objKey string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := EncryptObject(&buf, bytes.NewReader(plain), key, objKey); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// sealFirstFormat writes one FELISOS1 segment, so plain must fit in segmentSize.
func sealFirstFormat(t *testing.T, plain, key []byte) []byte {
	t.Helper()
	aead, err := newAEAD(key)
	if err != nil {
		t.Fatal(err)
	}
	prefix := []byte("7 bytes")
	return aead.Seal([]byte("FELISOS1"+string(prefix)), segmentNonce(prefix, 0, true), plain, []byte("FELISOS1"))
}

func TestEncryptRoundTrip(t *testing.T) {
	key := testKey(t)
	for _, n := range []int{0, 1, segmentSize - 1, segmentSize, segmentSize + 1, 3*segmentSize + 5} {
		plain := make([]byte, n)
		rand.Read(plain)
		sealed := seal(t, plain, key, testObject)
		if int64(len(sealed)) != SealedSize(int64(n)) {
			t.Errorf("n=%d: sealed %d bytes, SealedSize says %d", n, len(sealed), SealedSize(int64(n)))
		}
		var out bytes.Buffer
		if err := DecryptObject(&out, bytes.NewReader(sealed), key, testObject); err != nil {
			t.Fatalf("n=%d: decrypt: %v", n, err)
		}
		if !bytes.Equal(out.Bytes(), plain) {
			t.Fatalf("n=%d: round trip changed the data", n)
		}
	}
}

func TestObjectsInTheFirstFormatStillDecrypt(t *testing.T) {
	key := testKey(t)
	sealed := sealFirstFormat(t, []byte("world-alpha"), key)
	var out bytes.Buffer
	if err := DecryptObject(&out, bytes.NewReader(sealed), key, testObject); err != nil || out.String() != "world-alpha" {
		t.Fatalf("decrypt = %q, %v", out.String(), err)
	}
}

func TestDecryptRejectsTampering(t *testing.T) {
	key := testKey(t)
	plain := make([]byte, 3*segmentSize)
	rand.Read(plain)
	sealed := seal(t, plain, key, testObject)
	seg := segmentSize + 16

	flipped := bytes.Clone(sealed)
	flipped[headerSize+10] ^= 1
	cut := sealed[:headerSize+2*seg]
	swapped := bytes.Clone(sealed)
	copy(swapped[headerSize:], sealed[headerSize+seg:headerSize+2*seg])
	copy(swapped[headerSize+seg:], sealed[headerSize:headerSize+seg])

	cases := map[string]struct {
		data []byte
		key  []byte
	}{
		"wrong key":   {sealed, testKey(t)},
		"flipped bit": {flipped, key},
		"cut short":   {cut, key},
		"swapped":     {swapped, key},
		"header only": {sealed[:headerSize], key},
		"not ours":    {[]byte("PK\x03\x04 a zip file, not a sealed object"), key},
	}
	for name, c := range cases {
		if err := DecryptObject(io.Discard, bytes.NewReader(c.data), c.key, testObject); err == nil {
			t.Errorf("%s: decrypted without error", name)
		}
	}
	if err := DecryptObject(io.Discard, bytes.NewReader(sealed), testKey(t), testObject); !errors.Is(err, ErrAuth) {
		t.Errorf("wrong key error = %v, want ErrAuth", err)
	}
}

type memBucket struct {
	mu      sync.Mutex
	objs    map[string][]byte
	putErr  map[string]error
	puts    int
	removed []string
	// stall holds keys whose upload never finishes: Put waits out its context.
	stall map[string]bool
	// started lists every Put in the order it began.
	started  []string
	modified map[string]time.Time
	// getErr fails Get for a key the way an unreachable bucket would.
	getErr map[string]error
}

func newMemBucket() *memBucket {
	return &memBucket{objs: map[string][]byte{}, putErr: map[string]error{}}
}

func (b *memBucket) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	b.mu.Lock()
	b.started = append(b.started, key)
	b.mu.Unlock()
	if b.stall[key] {
		<-ctx.Done()
		return ctx.Err()
	}
	if err := b.putErr[key]; err != nil {
		io.Copy(io.Discard, r)
		return err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if int64(len(data)) != size {
		return fmt.Errorf("put %s: got %d bytes, declared %d", key, len(data), size)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objs[key] = data
	b.puts++
	return nil
}

func (b *memBucket) Get(_ context.Context, key string) (io.ReadCloser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.getErr[key]; err != nil {
		return nil, err
	}
	data, ok := b.objs[key]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, key)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (b *memBucket) List(_ context.Context, prefix string) ([]Object, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Object
	for k, v := range b.objs {
		if strings.HasPrefix(k, prefix) {
			out = append(out, Object{Key: k, Size: int64(len(v)), Modified: b.modified[k]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (b *memBucket) Remove(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.objs, key)
	b.removed = append(b.removed, key)
	return nil
}

type row struct {
	WorldBackup
	status  string
	expires time.Time
	offsite time.Time
}

type fakeCatalog struct {
	rows    []*row
	servers bool
}

func (c *fakeCatalog) HasServers(context.Context) (bool, error) { return c.servers, nil }

func (c *fakeCatalog) MarkCorrupt(_ context.Context, id string, _ time.Time) error {
	c.setCorrupt(id, true)
	return nil
}

func (c *fakeCatalog) MarkVerified(_ context.Context, id string, _ time.Time) error {
	c.setCorrupt(id, false)
	return nil
}

func (c *fakeCatalog) setCorrupt(id string, corrupt bool) {
	for _, r := range c.rows {
		if r.ID == id {
			r.Corrupt = corrupt
		}
	}
}

func (c *fakeCatalog) PendingWorlds(context.Context) ([]WorldBackup, error) {
	var out []WorldBackup
	for _, r := range c.rows {
		if r.status == "present" && r.offsite.IsZero() && !r.Corrupt {
			out = append(out, r.WorldBackup)
		}
	}
	return out, nil
}

func (c *fakeCatalog) PresentWorlds(context.Context) ([]WorldBackup, error) {
	var out []WorldBackup
	for _, r := range c.rows {
		if r.status == "present" {
			out = append(out, r.WorldBackup)
		}
	}
	return out, nil
}

func (c *fakeCatalog) MarkOffsite(_ context.Context, id string, at time.Time) error {
	for _, r := range c.rows {
		if r.ID == id {
			r.offsite = at
		}
	}
	return nil
}

func (c *fakeCatalog) UnmarkOffsite(_ context.Context, ids []string) (int64, error) {
	var n int64
	for _, r := range c.rows {
		if slices.Contains(ids, r.ID) && r.status == "present" && !r.offsite.IsZero() {
			r.offsite = time.Time{}
			n++
		}
	}
	return n, nil
}

func (c *fakeCatalog) ExpiredRefs(_ context.Context, now time.Time) ([]string, error) {
	var out []string
	for _, r := range c.rows {
		if (r.status == "deleted" || r.status == "expired") && r.expires.Before(now) && !r.offsite.IsZero() {
			out = append(out, r.Ref)
		}
	}
	return out, nil
}

func (c *fakeCatalog) NewestOffsite(context.Context) (time.Time, error) {
	var at time.Time
	for _, r := range c.rows {
		if r.offsite.After(at) {
			at = r.offsite
		}
	}
	return at, nil
}

func (c *fakeCatalog) KeptRefs(_ context.Context, now time.Time) ([]string, error) {
	var out []string
	for _, r := range c.rows {
		if r.status == "present" || !r.expires.Before(now) {
			out = append(out, r.Ref)
		}
	}
	return out, nil
}

func writeFile(t *testing.T, dir, name string, size int) []byte {
	t.Helper()
	data := make([]byte, size)
	rand.Read(data)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return data
}

var now = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)

// newSyncer syncs into a bucket that already records its key, as every bucket does after its first run.
func newSyncer(t *testing.T, cat *fakeCatalog) (*Syncer, *memBucket) {
	t.Helper()
	b := newMemBucket()
	key := testKey(t)
	b.objs[keyMark] = []byte(KeyID(key) + "\n")
	return &Syncer{
		Bucket: b, Catalog: cat, Key: key,
		ArchiveDir: t.TempDir(), DBDir: t.TempDir(), DBKeep: 2,
		Now: func() time.Time { return now },
	}, b
}

func TestSyncCopiesWorldsAndRecordsThem(t *testing.T) {
	cat := &fakeCatalog{rows: []*row{
		{WorldBackup: WorldBackup{ID: "b1", Server: "alpha", Ref: "/var/lib/felis/archives/alpha-1.tar.gz"}, status: "present"},
		{WorldBackup: WorldBackup{ID: "b2", Server: "beta", Ref: "/var/lib/felis/archives/beta-2.tar.gz"}, status: "present"},
	}}
	s, b := newSyncer(t, cat)
	alpha := writeFile(t, s.ArchiveDir, "alpha-1.tar.gz", 3*segmentSize+7)
	writeFile(t, s.ArchiveDir, "beta-2.tar.gz", 10)

	res, err := s.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v (%+v)", err, res)
	}
	if res.WorldsUploaded != 2 || res.WorldsPending != 0 || res.RemoteWorlds != 2 {
		t.Fatalf("result = %+v, want 2 uploaded, 0 pending, 2 remote", res)
	}
	for _, r := range cat.rows {
		if !r.offsite.Equal(now) {
			t.Errorf("row %s offsite_at = %v, want %v", r.ID, r.offsite, now)
		}
	}
	var out bytes.Buffer
	if err := DecryptObject(&out, bytes.NewReader(b.objs["worlds/alpha-1.tar.gz.fenc"]), s.Key, "worlds/alpha-1.tar.gz.fenc"); err != nil || !bytes.Equal(out.Bytes(), alpha) {
		t.Fatalf("stored alpha does not decrypt to the archive (err %v)", err)
	}

	puts := b.puts
	if res, err := s.Run(context.Background()); err != nil || res.WorldsUploaded != 0 || b.puts != puts {
		t.Fatalf("second run uploaded again: %+v, puts %d→%d, err %v", res, puts, b.puts, err)
	}
}

func TestSyncCopiesMarkedWorldsTheBucketLacks(t *testing.T) {
	earlier := now.Add(-48 * time.Hour)
	cat := &fakeCatalog{rows: []*row{
		{WorldBackup: WorldBackup{ID: "b1", Server: "alpha", Ref: "/a/alpha-1.tar.gz"}, status: "present", offsite: earlier},
		{WorldBackup: WorldBackup{ID: "b2", Server: "beta", Ref: "/a/beta-2.tar.gz"}, status: "present", offsite: earlier},
	}}
	s, b := newSyncer(t, cat)
	alpha := writeFile(t, s.ArchiveDir, "alpha-1.tar.gz", 100)
	beta := writeFile(t, s.ArchiveDir, "beta-2.tar.gz", 100)
	const betaKey = "worlds/beta-2.tar.gz.fenc"
	b.objs[betaKey] = seal(t, beta, s.Key, betaKey)

	if res, err := s.Run(context.Background()); err != nil || res.WorldsUploaded != 1 || res.WorldsPending != 0 {
		t.Fatalf("run = %+v, %v; want alpha uploaded and nothing pending", res, err)
	}
	var out bytes.Buffer
	const alphaKey = "worlds/alpha-1.tar.gz.fenc"
	if err := DecryptObject(&out, bytes.NewReader(b.objs[alphaKey]), s.Key, alphaKey); err != nil || !bytes.Equal(out.Bytes(), alpha) {
		t.Fatalf("the bucket's alpha does not decrypt to the archive (err %v)", err)
	}
	if !cat.rows[0].offsite.Equal(now) || !cat.rows[1].offsite.Equal(earlier) {
		t.Fatalf("offsite_at = %v, %v; want %v, %v", cat.rows[0].offsite, cat.rows[1].offsite, now, earlier)
	}
}

func TestSyncFailureLeavesRowPending(t *testing.T) {
	cat := &fakeCatalog{rows: []*row{
		{WorldBackup: WorldBackup{ID: "b1", Server: "alpha", Ref: "/a/alpha-1.tar.gz"}, status: "present"},
		{WorldBackup: WorldBackup{ID: "b2", Server: "beta", Ref: "/a/beta-2.tar.gz"}, status: "present"},
		{WorldBackup: WorldBackup{ID: "b3", Server: "gamma", Ref: "/a/gamma-3.tar.gz"}, status: "present"},
	}}
	s, b := newSyncer(t, cat)
	writeFile(t, s.ArchiveDir, "alpha-1.tar.gz", 100)
	writeFile(t, s.ArchiveDir, "beta-2.tar.gz", 100)
	b.putErr["worlds/alpha-1.tar.gz.fenc"] = errors.New("503 slow down")

	res, err := s.Run(context.Background())
	if err == nil {
		t.Fatal("run reported success despite a failed upload")
	}
	if !cat.rows[0].offsite.IsZero() {
		t.Error("the failed archive was recorded as copied")
	}
	if cat.rows[1].offsite.IsZero() {
		t.Error("the archive after the failure was not copied")
	}
	if res.WorldsPending != 1 || len(res.WorldsMissing) != 1 || !strings.Contains(res.WorldsMissing[0], "gamma") {
		t.Fatalf("result = %+v, want alpha pending, gamma missing", res)
	}
}

func TestSyncExpiresOnlyPastRetention(t *testing.T) {
	cat := &fakeCatalog{rows: []*row{
		{WorldBackup: WorldBackup{ID: "old", Ref: "/a/old.tar.gz"}, status: "deleted", expires: now.Add(-time.Hour), offsite: now.Add(-100 * 24 * time.Hour)},
		{WorldBackup: WorldBackup{ID: "evicted", Ref: "/a/evicted.tar.gz"}, status: "deleted", expires: now.Add(30 * 24 * time.Hour), offsite: now.Add(-24 * time.Hour)},
		{WorldBackup: WorldBackup{ID: "dropped", Ref: "/a/dropped.tar.gz"}, status: "expired", expires: now.Add(-time.Minute), offsite: now.Add(-24 * time.Hour)},
	}}
	s, b := newSyncer(t, cat)
	for _, k := range []string{"worlds/old.tar.gz.fenc", "worlds/evicted.tar.gz.fenc", "worlds/dropped.tar.gz.fenc", "worlds/unknown.tar.gz.fenc"} {
		b.objs[k] = []byte("x")
	}
	res, err := s.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(b.removed)
	if res.WorldsExpired != 2 || len(b.removed) != 2 || b.removed[0] != "worlds/dropped.tar.gz.fenc" || b.removed[1] != "worlds/old.tar.gz.fenc" {
		t.Fatalf("removed %v (expired %d), want the expired and the owner-deleted archive", b.removed, res.WorldsExpired)
	}
	if res.RemoteWorlds != 2 {
		t.Fatalf("remote worlds = %d, want 2 left", res.RemoteWorlds)
	}
}

func TestSyncDBKeepsNewestOfEachLabel(t *testing.T) {
	s, b := newSyncer(t, &fakeCatalog{})
	for _, name := range []string{
		"felis-db-20260920T030000Z-daily.tar",
		"felis-db-20260922T030000Z-daily.tar",
		"felis-db-20260923T030000Z-manual.tar",
		"felis-db-20260923T040000Z-manual.tar",
		"felis-db-20260923T050000Z-manual.tar",
		"felis-db-20260924T030000Z-daily.tar",
	} {
		writeFile(t, s.DBDir, name, 50)
	}
	b.objs["db/felis-db-20260901T030000Z-daily.tar.fenc"] = []byte("old")
	b.objs["db/notes.txt"] = []byte("not ours")

	res, err := s.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.DBUploaded != 4 || res.RemoteDB != 4 || res.NewestDB != "felis-db-20260924T030000Z-daily.tar" {
		t.Fatalf("result = %+v, want the newest 2 of each label uploaded", res)
	}
	var keys []string
	for k := range b.objs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := "db/felis-db-20260922T030000Z-daily.tar.fenc db/felis-db-20260923T040000Z-manual.tar.fenc " +
		"db/felis-db-20260923T050000Z-manual.tar.fenc db/felis-db-20260924T030000Z-daily.tar.fenc db/notes.txt " + keyMark
	if strings.Join(keys, " ") != want {
		t.Fatalf("bucket = %v, want %s", keys, want)
	}
	listed, err := ListDB(context.Background(), b)
	if err != nil || len(listed) != 4 || listed[0].Key != "felis-db-20260924T030000Z-daily.tar" {
		t.Fatalf("ListDB = %+v, %v", listed, err)
	}
}

func TestFetchWorldsRestoresVolume(t *testing.T) {
	cat := &fakeCatalog{rows: []*row{
		{WorldBackup: WorldBackup{ID: "b1", Server: "alpha", Ref: "/a/alpha-1.tar.gz"}, status: "present"},
		{WorldBackup: WorldBackup{ID: "b2", Server: "beta", Ref: "/a/beta-2.tar.gz"}, status: "present"},
		{WorldBackup: WorldBackup{ID: "b3", Server: "gamma", Ref: "/a/gamma-3.tar.gz"}, status: "present"},
	}}
	s, b := newSyncer(t, cat)
	alpha := writeFile(t, s.ArchiveDir, "alpha-1.tar.gz", segmentSize+3)
	writeFile(t, s.ArchiveDir, "beta-2.tar.gz", 20)
	if res, err := s.Run(context.Background()); err != nil || len(res.WorldsMissing) != 1 {
		t.Fatalf("run = %+v, %v; want gamma reported missing", res, err)
	}

	fresh := t.TempDir()
	os.WriteFile(filepath.Join(fresh, "beta-2.tar.gz"), []byte("kept"), 0o600)
	res, err := FetchWorlds(context.Background(), b, cat, s.Key, DirArchives(fresh), nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Fetched, ",") != "alpha-1.tar.gz" || len(res.Missing) != 1 {
		t.Fatalf("fetch = %+v, want alpha fetched, gamma missing", res)
	}
	got, _ := os.ReadFile(filepath.Join(fresh, "alpha-1.tar.gz"))
	if !bytes.Equal(got, alpha) {
		t.Fatal("fetched alpha differs from the original")
	}
	if kept, _ := os.ReadFile(filepath.Join(fresh, "beta-2.tar.gz")); string(kept) != "kept" {
		t.Fatal("fetch overwrote an archive already on the volume")
	}

	// A wrong key leaves no file behind, partial or whole.
	other := t.TempDir()
	if err := FetchObject(context.Background(), b, testKey(t), "worlds/alpha-1.tar.gz.fenc", filepath.Join(other, "alpha-1.tar.gz"), 0o600); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong key fetch = %v, want ErrAuth", err)
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Fatalf("wrong key left files: %v", entries)
	}
}

func TestWorldKeyRejectsOddRefs(t *testing.T) {
	if k, ok := WorldKey("/var/lib/felis/archives/alpha-1.tar.gz"); !ok || k != "worlds/alpha-1.tar.gz.fenc" {
		t.Fatalf("WorldKey = %q, %v", k, ok)
	}
	for _, ref := range []string{"", "/", "..", "/a/.."} {
		if _, ok := WorldKey(ref); ok {
			t.Errorf("WorldKey(%q) accepted", ref)
		}
	}
}

func TestEncryptObjectBindsObjectKey(t *testing.T) {
	key := testKey(t)
	var bufA, bufB bytes.Buffer
	if err := EncryptObject(&bufA, bytes.NewReader([]byte("world-alpha")), key, "worlds/alpha-1.tar.gz.fenc"); err != nil {
		t.Fatal(err)
	}
	if err := EncryptObject(&bufB, bytes.NewReader([]byte("world-beta")), key, "worlds/beta-2.tar.gz.fenc"); err != nil {
		t.Fatal(err)
	}
	if int64(bufA.Len()) != SealedSize(int64(len("world-alpha"))) {
		t.Fatalf("v2 sealed size = %d, want %d", bufA.Len(), SealedSize(int64(len("world-alpha"))))
	}
	var out bytes.Buffer
	if err := DecryptObject(&out, bytes.NewReader(bufA.Bytes()), key, "worlds/alpha-1.tar.gz.fenc"); err != nil || out.String() != "world-alpha" {
		t.Fatalf("matching key decrypt = %q, %v", out.String(), err)
	}
	if err := DecryptObject(io.Discard, bytes.NewReader(bufA.Bytes()), key, "worlds/beta-2.tar.gz.fenc"); !errors.Is(err, ErrAuth) {
		t.Fatalf("swapped key decrypt = %v, want ErrAuth", err)
	}

	b := newMemBucket()
	b.objs["worlds/alpha-1.tar.gz.fenc"] = bufB.Bytes()
	b.objs["worlds/beta-2.tar.gz.fenc"] = bufA.Bytes()
	dir := t.TempDir()
	if err := FetchObject(context.Background(), b, key, "worlds/alpha-1.tar.gz.fenc", filepath.Join(dir, "alpha-1.tar.gz"), 0o600); !errors.Is(err, ErrAuth) {
		t.Fatalf("FetchObject on swapped v2 object = %v, want ErrAuth", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("swapped fetch left files: %v", entries)
	}
}

func sumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestSyncDBKeepsOldBundlesUntilNewOnesAreCopied(t *testing.T) {
	s, b := newSyncer(t, &fakeCatalog{})
	copied := []string{"felis-db-20260922T030000Z-daily.tar", "felis-db-20260923T030000Z-daily.tar"}
	for _, name := range copied {
		b.objs[DBKey(name)] = []byte("copied")
	}
	fresh := "felis-db-20260924T030000Z-daily.tar"
	writeFile(t, s.DBDir, fresh, 50)
	b.putErr[DBKey(fresh)] = errors.New("quota exceeded")

	res, err := s.Run(context.Background())
	if err == nil {
		t.Fatal("run reported success despite a failed upload")
	}
	if got := dbKeys(b); !slices.Equal(got, copied) {
		t.Fatalf("bucket bundles = %v, want %v kept", got, copied)
	}
	if res.RemoteDB != 2 || res.NewestDB != copied[1] {
		t.Fatalf("result = %+v, want 2 bundles held, %s newest", res, copied[1])
	}
}

func TestSyncKeepsTheGoodCopyOfADamagedArchive(t *testing.T) {
	whole := make([]byte, segmentSize+100)
	rand.Read(whole)
	flipped := bytes.Clone(whole)
	flipped[10] ^= 1
	for name, damaged := range map[string][]byte{"cut short": whole[:segmentSize], "changed": append(flipped, 'x')} {
		t.Run(name, func(t *testing.T) {
			cat := &fakeCatalog{rows: []*row{
				{WorldBackup: WorldBackup{ID: "b1", Server: "alpha", Ref: "/a/alpha-1.tar.gz", SHA256: sumHex(whole)}, status: "present"},
			}}
			s, b := newSyncer(t, cat)
			const key = "worlds/alpha-1.tar.gz.fenc"
			b.objs[key] = seal(t, whole, s.Key, key)
			if err := os.WriteFile(filepath.Join(s.ArchiveDir, "alpha-1.tar.gz"), damaged, 0o600); err != nil {
				t.Fatal(err)
			}

			if _, err := s.Run(context.Background()); err == nil {
				t.Error("run reported success despite a damaged archive")
			}
			var out bytes.Buffer
			if err := DecryptObject(&out, bytes.NewReader(b.objs[key]), s.Key, key); err != nil || !bytes.Equal(out.Bytes(), whole) {
				t.Fatalf("the good copy was replaced (err %v)", err)
			}
			if !cat.rows[0].offsite.IsZero() {
				t.Error("the damaged archive was recorded as copied")
			}
			if !cat.rows[0].Corrupt {
				t.Error("the damaged archive is not marked as damaged")
			}

			sent := len(b.started)
			if _, err := s.Run(context.Background()); err != nil || len(b.started) != sent {
				t.Errorf("second run = %v, uploads %v; want the damaged archive left out", err, b.started[sent:])
			}
		})
	}
}

func TestFetchWorldsClearsTheDamageMarkOfIntactArchives(t *testing.T) {
	world := func(id string, data []byte) *row {
		return &row{WorldBackup: WorldBackup{ID: id, Server: id, Ref: "/a/" + id + ".tar.gz", SHA256: sumHex(data), Corrupt: true}, status: "present"}
	}
	data := []byte("a world")
	cat := &fakeCatalog{rows: []*row{world("restored", data), world("intact", data), world("broken", data)}}
	s, b := newSyncer(t, cat)
	const key = "worlds/restored.tar.gz.fenc"
	b.objs[key] = seal(t, data, s.Key, key)
	for name, content := range map[string][]byte{"intact.tar.gz": data, "broken.tar.gz": []byte("a w0rld")} {
		if err := os.WriteFile(filepath.Join(s.ArchiveDir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := FetchWorlds(context.Background(), b, cat, s.Key, DirArchives(s.ArchiveDir), nil); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{false, false, true} {
		if r := cat.rows[i]; r.Corrupt != want {
			t.Errorf("archive %s marked as damaged = %v, want %v", r.ID, r.Corrupt, want)
		}
	}
}

func TestFetchWorldsRejectsSwappedOrTamperedDigest(t *testing.T) {
	alpha := []byte("alpha-world-bytes")
	beta := []byte("beta-world-bytes")
	cat := &fakeCatalog{rows: []*row{
		{WorldBackup: WorldBackup{ID: "b1", Server: "alpha", Ref: "/a/alpha-1.tar.gz", SHA256: sumHex(alpha)}, status: "present"},
		{WorldBackup: WorldBackup{ID: "b2", Server: "beta", Ref: "/a/beta-2.tar.gz", SHA256: sumHex(beta)}, status: "present"},
	}}
	s, b := newSyncer(t, cat)
	os.WriteFile(filepath.Join(s.ArchiveDir, "alpha-1.tar.gz"), alpha, 0o644)
	os.WriteFile(filepath.Join(s.ArchiveDir, "beta-2.tar.gz"), beta, 0o644)
	if _, err := s.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	b.objs["worlds/beta-2.tar.gz.fenc"] = b.objs["worlds/alpha-1.tar.gz.fenc"]
	fresh := t.TempDir()
	res, err := FetchWorlds(context.Background(), b, cat, s.Key, DirArchives(fresh), nil)
	if !errors.Is(err, ErrIncomplete) || len(res.Unreadable) != 1 || !strings.Contains(res.Unreadable[0], "beta-2.tar.gz") {
		t.Fatalf("swapped v2 fetch = %+v, %v; want beta reported as damaged", res, err)
	}
	if _, err := os.Stat(filepath.Join(fresh, "beta-2.tar.gz")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("swapped v2 world written to disk: %v", err)
	}

	legacyBucket := newMemBucket()
	legacyBucket.objs["worlds/alpha-1.tar.gz.fenc"] = sealFirstFormat(t, alpha, s.Key)
	legacyBucket.objs["worlds/beta-2.tar.gz.fenc"] = sealFirstFormat(t, alpha, s.Key)
	legacyDir := t.TempDir()
	res, err = FetchWorlds(context.Background(), legacyBucket, cat, s.Key, DirArchives(legacyDir), nil)
	if !errors.Is(err, ErrIncomplete) || len(res.Unreadable) != 1 || !strings.Contains(res.Unreadable[0], "catalog records") {
		t.Fatalf("swapped v1 fetch = %+v, %v; want a digest mismatch reported as damage", res, err)
	}
	if _, err := os.Stat(filepath.Join(legacyDir, "beta-2.tar.gz")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("swapped v1 world written to disk: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(legacyDir, "alpha-1.tar.gz")); err != nil || !bytes.Equal(got, alpha) {
		t.Fatalf("valid v1 world = %q, %v", got, err)
	}
}
