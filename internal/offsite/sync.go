// Package offsite maintains encrypted recovery copies of worlds, database bundles, registry images and uploads in S3-compatible storage.
package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/dbbackup"
)

const (
	worldsDir = "worlds/"
	dbDir     = "db/"
	objExt    = ".fenc"
)

func WorldKey(ref string) (string, bool) {
	name := path.Base(ref)
	if !safeName(name) {
		return "", false
	}
	return worldsDir + name + objExt, true
}

func DBKey(bundle string) string { return dbDir + bundle + objExt }

func safeName(name string) bool {
	return name != "" && name != "." && name != ".." && name != "/" && !strings.ContainsAny(name, `/\`)
}

type WorldBackup struct {
	ID      string
	Server  string
	Ref     string
	SHA256  string
	Created time.Time
	Corrupt bool // the archive was found damaged, perhaps while it was missing
}

type Catalog interface {
	HasServers(ctx context.Context) (bool, error)
	MarkCorrupt(ctx context.Context, id string, at time.Time) error
	// MarkVerified clears the damage mark of an archive that matches its recorded SHA-256.
	MarkVerified(ctx context.Context, id string, at time.Time) error
	PendingWorlds(ctx context.Context) ([]WorldBackup, error)
	MarkOffsite(ctx context.Context, id string, at time.Time) error
	// UnmarkOffsite makes copied archives pending again and returns how many were marked.
	UnmarkOffsite(ctx context.Context, ids []string) (int64, error)
	ExpiredRefs(ctx context.Context, now time.Time) ([]string, error)
	PresentWorlds(ctx context.Context) ([]WorldBackup, error)
	// NewestOffsite returns zero when no archive has been copied.
	NewestOffsite(ctx context.Context) (time.Time, error)
	// KeptRefs retains present archives and nonpresent rows until expires_at.
	KeptRefs(ctx context.Context, now time.Time) ([]string, error)
}

type Syncer struct {
	Bucket  Bucket
	Catalog Catalog
	Key     []byte
	// Archives, when set, stands in for ArchiveDir; with neither, no archive volume is available.
	Archives   Archives
	ArchiveDir string
	DBDir      string
	DBKeep     int // bundles of each label
	// Snapshot=nil disables fresh dbbackup.LabelOffsite bundles.
	Snapshot func(ctx context.Context) error
	// OrphanAfter=0 preserves unreferenced world objects.
	OrphanAfter time.Duration
	Images      ImageSource
	// ImagePins=nil excludes felis/ and mirror/; otherwise copy only pinned digests from those repositories.
	ImagePins  func(ctx context.Context) (map[string][]string, error)
	UploadsDir string
	Lease      *Lease // nil disables writer checks
	// RenewEvery is how often a long pass renews the writer record; zero selects defaultRenewEvery.
	RenewEvery time.Duration
	// Upload budget is UploadGrace plus size/MinRate in bytes per second; zero selects defaults.
	UploadGrace time.Duration
	MinRate     int64
	Now         func() time.Time
	Log         io.Writer
}

// Apply deadlines per object so a large archive cannot starve the rest of a sync pass.
const (
	defaultUploadGrace = 10 * time.Minute
	defaultMinRate     = 512 << 10 // bytes per second
)

func (s *Syncer) uploadBudget(size int64) time.Duration {
	grace := s.UploadGrace
	if grace <= 0 {
		grace = defaultUploadGrace
	}
	return grace + time.Duration(float64(SealedSize(size))/float64(s.rate())*float64(time.Second))
}

func (s *Syncer) rate() int64 {
	if s.MinRate > 0 {
		return s.MinRate
	}
	return defaultMinRate
}

type Result struct {
	WorldsUploaded      int      `json:"worlds_uploaded"`
	BytesUploaded       int64    `json:"bytes_uploaded"`
	WorldsPending       int      `json:"worlds_pending"`
	WorldsMissing       []string `json:"worlds_missing,omitempty"`
	WorldsExpired       int      `json:"worlds_expired"`
	RemoteWorlds        int      `json:"remote_worlds"`
	RemoteBytes         int64    `json:"remote_bytes"`
	DBUploaded          int      `json:"db_uploaded"`
	DBPruned            int      `json:"db_pruned"`
	RemoteDB            int      `json:"remote_db"`
	NewestDB            string   `json:"newest_db,omitempty"`
	ImageIndex          string   `json:"image_index,omitempty"`
	ImageRepos          int      `json:"image_repos"`
	Images              int      `json:"images"`
	ImagesUploaded      int      `json:"images_uploaded"`
	ImageBlobsUploaded  int      `json:"image_blobs_uploaded"`
	ImageObjectsPruned  int      `json:"image_objects_pruned"`
	RemoteImageBytes    int64    `json:"remote_image_bytes"`
	ImagesIncomplete    []string `json:"images_incomplete,omitempty"`
	UploadIndex         string   `json:"upload_index,omitempty"`
	Uploads             int      `json:"uploads"`
	UploadsUploaded     int      `json:"uploads_uploaded"`
	UploadObjectsPruned int      `json:"upload_objects_pruned"`
	RemoteUploadBytes   int64    `json:"remote_upload_bytes"`
	Errors              []string `json:"errors,omitempty"`
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Syncer) logf(format string, args ...any) {
	if s.Log != nil {
		fmt.Fprintf(s.Log, "felis offsite: "+format+"\n", args...)
	}
}

// Run sends database bundles before large archives and continues after individual failures, returning an error if any step failed.
func (s *Syncer) Run(ctx context.Context) (Result, error) {
	var res Result
	fail := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		res.Errors = append(res.Errors, msg)
		s.logf("%s", msg)
	}

	// Check encryption key and writer ownership before any upload or pruning.
	if err := claim(ctx, s.Bucket, s.Key, s.Lease, s.now()); err != nil {
		return res, err
	}
	remoteWorlds, err := s.listSizes(ctx, worldsDir)
	if err != nil {
		return res, fmt.Errorf("list %s in the bucket: %w", worldsDir, err)
	}
	ctx, release := s.holdLease(ctx)
	defer release()
	err = s.runSteps(ctx, []func(){
		func() { s.syncDB(ctx, &res, fail) },
		// A bundle with the server definitions goes ahead of the worlds, which can take many hours.
		func() { s.snapshotDB(ctx, &res, fail) },
		func() { s.unmarkAbsent(ctx, remoteWorlds, fail) },
		func() { s.syncWorlds(ctx, remoteWorlds, &res, fail) },
		func() { s.snapshotDB(ctx, &res, fail) },
		func() { s.syncImages(ctx, &res, fail) },
		func() { s.syncUploads(ctx, &res, fail) },
		func() { s.expireWorlds(ctx, remoteWorlds, &res, fail) },
		func() { s.sweepWorlds(ctx, remoteWorlds, &res, fail) },
	})

	for _, size := range remoteWorlds {
		res.RemoteWorlds++
		res.RemoteBytes += size
	}
	if err != nil {
		return res, err
	}
	if len(res.Errors) > 0 {
		return res, fmt.Errorf("%d of this run's steps failed; first: %s", len(res.Errors), res.Errors[0])
	}
	return res, nil
}

// runSteps ends the pass before the next step once this host is no longer the bucket's writer.
func (s *Syncer) runSteps(ctx context.Context, steps []func()) error {
	for _, step := range steps {
		if err := s.stillWriter(ctx); err != nil {
			return err
		}
		step()
	}
	return lostLease(ctx)
}

func (s *Syncer) listSizes(ctx context.Context, prefix string) (map[string]int64, error) {
	objs, err := s.Bucket.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(objs))
	for _, o := range objs {
		out[o.Key] = o.Size
	}
	return out, nil
}

// unmarkAbsent makes archives pending again whose copy this bucket lacks, so the reaper waits for them too.
func (s *Syncer) unmarkAbsent(ctx context.Context, remote map[string]int64, fail func(string, ...any)) {
	worlds, err := s.Catalog.PresentWorlds(ctx)
	if err != nil {
		fail("list the world archives the bucket should hold: %v", err)
		return
	}
	var absent []string
	for _, w := range worlds {
		key, ok := WorldKey(w.Ref)
		if _, held := remote[key]; ok && !held {
			absent = append(absent, w.ID)
		}
	}
	if len(absent) == 0 {
		return
	}
	n, err := s.Catalog.UnmarkOffsite(ctx, absent)
	if err != nil {
		fail("mark the world archives the bucket lacks for another copy: %v", err)
		return
	}
	if n > 0 {
		s.logf("%d world archives recorded as copied are not in the bucket; they are copied again", n)
	}
}

func (s *Syncer) syncWorlds(ctx context.Context, remote map[string]int64, res *Result, fail func(string, ...any)) {
	pending, err := s.Catalog.PendingWorlds(ctx)
	if err != nil {
		fail("list world archives waiting for a copy: %v", err)
		return
	}
	archives := s.Archives
	if archives == nil && s.ArchiveDir != "" {
		archives = DirArchives(s.ArchiveDir)
	}
	if archives == nil {
		res.WorldsPending = len(pending)
		if len(pending) > 0 {
			fail("%d world archives wait for a copy, but there is no archive volume to read them from", len(pending))
		}
		return
	}
	for _, w := range pending {
		if ctx.Err() != nil {
			fail("stopped: %v", ctx.Err())
			res.WorldsPending++
			continue
		}
		key, ok := WorldKey(w.Ref)
		if !ok {
			fail("world archive %s of %s has an unusable path %q", w.ID, w.Server, w.Ref)
			res.WorldsPending++
			continue
		}
		name := path.Base(w.Ref)
		local, err := archives.Size(ctx, name)
		if errors.Is(err, os.ErrNotExist) {
			res.WorldsMissing = append(res.WorldsMissing, fmt.Sprintf("%s (%s, backup %s)", name, w.Server, w.ID))
			continue
		}
		if err != nil {
			fail("world archive %s: %v", name, err)
			res.WorldsPending++
			continue
		}
		want := SealedSize(local)
		// If an earlier run uploaded but did not record an object, record it without resending.
		if size, ok := remote[key]; !ok || size != want {
			if err := s.putArchive(ctx, archives, key, name, w.SHA256, local); err != nil {
				fail("upload %s (%s): %v", name, w.Server, err)
				res.WorldsPending++
				s.markDamaged(ctx, archives, w, err, fail)
				continue
			}
			remote[key] = want
			res.WorldsUploaded++
			res.BytesUploaded += local
			s.logf("copied world archive %s (%s, %s)", name, w.Server, HumanBytes(local))
		}
		if err := s.Catalog.MarkOffsite(ctx, w.ID, s.now()); err != nil {
			fail("record the copy of %s: %v", name, err)
			res.WorldsPending++
		}
	}
}

// markDamaged takes an archive that failed its checksum during the upload out of later runs, unless a second read matches.
func (s *Syncer) markDamaged(ctx context.Context, a Archives, w WorldBackup, uploadErr error, fail func(string, ...any)) {
	name := path.Base(w.Ref)
	var mismatch damagedError
	if !errors.As(uploadErr, &mismatch) || hashesTo(ctx, a, name, w.SHA256) {
		return
	}
	if err := s.Catalog.MarkCorrupt(ctx, w.ID, s.now()); err != nil {
		fail("mark %s as damaged: %v", name, err)
		return
	}
	s.logf("world archive %s (%s) is marked as damaged and is not copied again", name, w.Server)
}

func (s *Syncer) syncDB(ctx context.Context, res *Result, fail func(string, ...any)) {
	if s.DBDir == "" {
		return
	}
	keep := s.DBKeep
	if keep < 1 {
		keep = 1
	}
	local, err := dbbackup.List(s.DBDir)
	if err != nil {
		fail("list database bundles in %s: %v", s.DBDir, err)
		return
	}
	remote, err := s.listSizes(ctx, dbDir)
	if err != nil {
		fail("list %s in the bucket: %v", dbDir, err)
		return
	}
	// Send only bundles retained across local and remote history so older local bundles are not repeatedly uploaded then pruned.
	names := map[string]bool{}
	for key := range remote {
		name := strings.TrimSuffix(strings.TrimPrefix(key, dbDir), objExt)
		if _, _, ok := dbbackup.ParseBundleName(name); ok && strings.HasSuffix(key, objExt) {
			names[name] = true
		}
	}
	for _, b := range local {
		names[b.Name] = true
	}
	ranked := slices.SortedFunc(maps.Keys(names), newestFirst(s.now()))
	kept := keptBundles(ranked, keep)
	for _, b := range local {
		if !kept[b.Name] {
			continue
		}
		key := DBKey(b.Name)
		want := SealedSize(b.Size)
		if size, ok := remote[key]; ok && size == want {
			continue
		}
		if err := s.putFile(ctx, key, b.Path, b.Size); err != nil {
			fail("upload database bundle %s: %v", b.Name, err)
			continue
		}
		remote[key] = want
		res.DBUploaded++
		res.BytesUploaded += b.Size
		s.logf("copied database bundle %s (%s)", b.Name, HumanBytes(b.Size))
	}
	if err := s.stillWriter(ctx); err != nil {
		fail("%v", err)
		return
	}
	// Only a bundle that reached the bucket replaces an older one.
	held := slices.DeleteFunc(ranked, func(name string) bool {
		_, ok := remote[DBKey(name)]
		return !ok
	})
	kept = keptBundles(held, keep)
	res.RemoteDB, res.NewestDB = 0, ""
	for _, name := range held {
		if !kept[name] {
			err := s.Bucket.Remove(ctx, DBKey(name))
			if err == nil {
				res.DBPruned++
				continue
			}
			fail("prune database bundle %s: %v", name, err)
		}
		res.RemoteDB++
		if res.NewestDB == "" {
			res.NewestDB = name
		}
	}
}

// newestFirst orders bundle names by their time, with postdated ones after all others.
func newestFirst(now time.Time) func(a, b string) int {
	postdated := func(name string) bool {
		created, _, _ := dbbackup.ParseBundleName(name)
		return dbbackup.Postdated(created, now)
	}
	return func(a, b string) int {
		late := postdated(a)
		if late == postdated(b) {
			return strings.Compare(b, a)
		}
		if late {
			return 1
		}
		return -1
	}
}

// keptBundles keeps the newest bundles of each label.
func keptBundles(ranked []string, keep int) map[string]bool {
	kept := map[string]bool{}
	n := map[string]int{}
	for _, name := range ranked {
		_, label, _ := dbbackup.ParseBundleName(name)
		n[label]++
		if n[label] <= keep {
			kept[name] = true
		}
	}
	return kept
}

// snapshotEvery renews the off-site snapshot on a platform that takes no daily bundle of its own.
const snapshotEvery = 24 * time.Hour

// snapshotDB uploads a bundle with the server definitions unless the newest one is such a snapshot, still recent, and no archive was copied after it.
func (s *Syncer) snapshotDB(ctx context.Context, res *Result, fail func(string, ...any)) {
	if s.Snapshot == nil || s.DBDir == "" {
		return
	}
	copied, err := s.Catalog.NewestOffsite(ctx)
	if err != nil {
		fail("read when an archive was last copied: %v", err)
		return
	}
	taken, label, _ := dbbackup.ParseBundleName(res.NewestDB)
	recent := s.now().Sub(taken).Abs() < snapshotEvery
	if label == dbbackup.LabelOffsite && recent && !copied.Truncate(time.Second).After(taken) {
		return
	}
	hasServers, err := s.Catalog.HasServers(ctx)
	if err != nil {
		fail("read whether the platform has servers: %v", err)
		return
	}
	if copied.IsZero() && !hasServers {
		return
	}
	if err := s.Snapshot(ctx); err != nil {
		fail("take a database bundle with the server definitions: %v", err)
		return
	}
	s.syncDB(ctx, res, fail)
}

func (s *Syncer) expireWorlds(ctx context.Context, remote map[string]int64, res *Result, fail func(string, ...any)) {
	refs, err := s.Catalog.ExpiredRefs(ctx, s.now())
	if err != nil {
		fail("list expired world archives: %v", err)
		return
	}
	for _, ref := range refs {
		key, ok := WorldKey(ref)
		if !ok {
			continue
		}
		if _, ok := remote[key]; !ok {
			continue
		}
		if err := s.Bucket.Remove(ctx, key); err != nil {
			fail("remove expired %s: %v", key, err)
			continue
		}
		delete(remote, key)
		res.WorldsExpired++
	}
}

// sweepWorlds preserves young or age-unknown orphans and sweeps nothing when the catalog is empty, as on a host awaiting database restore.
func (s *Syncer) sweepWorlds(ctx context.Context, remote map[string]int64, res *Result, fail func(string, ...any)) {
	if s.OrphanAfter <= 0 {
		return
	}
	refs, err := s.Catalog.KeptRefs(ctx, s.now())
	if err != nil {
		fail("list the world archives the bucket keeps: %v", err)
		return
	}
	if len(refs) == 0 {
		return
	}
	kept := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if key, ok := WorldKey(ref); ok {
			kept[key] = true
		}
	}
	objs, err := s.Bucket.List(ctx, worldsDir)
	if err != nil {
		fail("list %s in the bucket: %v", worldsDir, err)
		return
	}
	cutoff := s.now().Add(-s.OrphanAfter)
	var young []string
	for _, o := range objs {
		if _, ok := remote[o.Key]; !ok || kept[o.Key] || !strings.HasSuffix(o.Key, objExt) {
			continue
		}
		if o.Modified.IsZero() || o.Modified.After(cutoff) {
			young = append(young, path.Base(o.Key))
			continue
		}
		if err := s.Bucket.Remove(ctx, o.Key); err != nil {
			fail("remove %s, which no backup records: %v", o.Key, err)
			continue
		}
		delete(remote, o.Key)
		res.WorldsExpired++
		s.logf("removed world archive %s: no backup records it, and it was copied %s ago, past the longest retention", path.Base(o.Key), s.now().Sub(o.Modified).Round(time.Hour))
	}
	if len(young) > 0 {
		s.logf("%d world archives in the bucket have no backup record (a database restored from an older bundle?); each goes once it is older than %s: %s",
			len(young), s.OrphanAfter, strings.Join(young[:min(len(young), 5)], ", "))
	}
}

func (s *Syncer) putFile(ctx context.Context, key, p string, size int64) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	// Bound reads to the declared file size; the bucket detects a source that became shorter.
	return s.putStream(ctx, key, io.LimitReader(f, size), size)
}

// putArchive leaves the object in the bucket as it is when the archive does not hash to a non-empty sum.
func (s *Syncer) putArchive(ctx context.Context, a Archives, key, name, sum string, size int64) error {
	rc, err := a.Open(ctx, name)
	if err != nil {
		return err
	}
	defer rc.Close()
	src := io.LimitReader(rc, size)
	if sum != "" {
		src = newDigestReader(src, "sha256:"+strings.ToLower(strings.TrimSpace(sum)), size)
	}
	return s.putStream(ctx, key, src, size)
}

// putStream uses a known sealed length and per-object deadline, failing on source errors without buffering the whole object.
func (s *Syncer) putStream(ctx context.Context, key string, src io.Reader, size int64) error {
	budget := s.uploadBudget(size)
	putCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	pr, pw := io.Pipe()
	go func() {
		pw.CloseWithError(EncryptObject(pw, src, s.Key, key))
	}()
	err := s.Bucket.Put(putCtx, key, pr, SealedSize(size))
	pr.CloseWithError(errors.New("upload finished"))
	if err != nil && ctx.Err() == nil && errors.Is(putCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("not finished within %s (%s at under %s/s); the next run tries again: %w",
			budget.Round(time.Minute), HumanBytes(SealedSize(size)), HumanBytes(s.rate()), err)
	}
	return err
}

type FetchResult struct {
	Fetched []string
	Present int
	Missing []string
	FetchProblems
}

// FetchWorlds stores the archives the volume lacks and clears the damage mark of each one that matches its recorded SHA-256.
func FetchWorlds(ctx context.Context, b Bucket, cat Catalog, key []byte, archives Archives, log io.Writer) (FetchResult, error) {
	var res FetchResult
	worlds, err := cat.PresentWorlds(ctx)
	if err != nil {
		return res, err
	}
	res.Present = len(worlds)
	for _, w := range worlds {
		objKey, ok := WorldKey(w.Ref)
		if !ok {
			res.note(w.ID, damaged("unusable path %q", w.Ref))
			continue
		}
		name := path.Base(w.Ref)
		_, err := archives.Size(ctx, name)
		inPlace := err == nil
		if errors.Is(err, os.ErrNotExist) {
			err = fetchWorld(ctx, b, key, objKey, archives, name, w.SHA256)
		}
		if errors.Is(err, ErrNotFound) {
			res.Missing = append(res.Missing, fmt.Sprintf("%s (%s)", name, w.Server))
			continue
		}
		if err != nil {
			res.note(name, err)
			continue
		}
		if !inPlace {
			res.Fetched = append(res.Fetched, name)
			if log != nil {
				fmt.Fprintf(log, "felis offsite: restored %s (%s)\n", name, w.Server)
			}
		}
		if w.SHA256 == "" || inPlace && !(w.Corrupt && hashesTo(ctx, archives, name, w.SHA256)) {
			continue
		}
		if err := cat.MarkVerified(ctx, w.ID, time.Now()); err != nil {
			return res, fmt.Errorf("record %s as verified: %w", name, err)
		}
	}
	return res, res.outcome("archives")
}

// alignOwner changes ownership only as root; otherwise restored archives remain readable under caller ownership.
func alignOwner(file, dir string) {
	if os.Geteuid() != 0 {
		return
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		_ = os.Lchown(file, int(st.Uid), int(st.Gid))
	}
}

func FetchObject(ctx context.Context, b Bucket, key []byte, objKey, dst string, mode os.FileMode) error {
	return fetchObjectVerified(ctx, b, key, objKey, dst, mode, "")
}

func fetchObjectVerified(ctx context.Context, b Bucket, key []byte, objKey, dst string, mode os.FileMode, wantSHA256 string) error {
	rc, err := b.Get(ctx, objKey)
	if err != nil {
		return err
	}
	defer rc.Close()
	return writeVerified(dst, mode, wantSHA256, func(w io.Writer) error { return DecryptObject(w, rc, key, objKey) })
}

func fetchWorld(ctx context.Context, b Bucket, key []byte, objKey string, archives Archives, name, wantSHA256 string) error {
	rc, err := b.Get(ctx, objKey)
	if err != nil {
		return err
	}
	defer rc.Close()
	return archives.Put(ctx, name, wantSHA256, func(w io.Writer) error { return DecryptObject(w, rc, key, objKey) })
}

func CheckDBManifest(name string, m dbbackup.Manifest) error {
	t, label, ok := dbbackup.ParseBundleName(name)
	if !ok {
		return fmt.Errorf("offsite: %q is not a valid database bundle name", name)
	}
	if m.Label != label || !m.CreatedAt.UTC().Truncate(time.Second).Equal(t.UTC()) {
		return fmt.Errorf("offsite: database bundle %s manifest records %s (%s), which does not match its object name",
			name, m.CreatedAt.UTC().Format(time.RFC3339), m.Label)
	}
	return nil
}

func ListDB(ctx context.Context, b Bucket) ([]Object, error) {
	objs, err := b.List(ctx, dbDir)
	if err != nil {
		return nil, err
	}
	var out []Object
	for _, o := range objs {
		name := strings.TrimSuffix(strings.TrimPrefix(o.Key, dbDir), objExt)
		if _, _, ok := dbbackup.ParseBundleName(name); !ok || !strings.HasSuffix(o.Key, objExt) {
			continue
		}
		o.Key = name
		out = append(out, o)
	}
	newest := newestFirst(time.Now())
	slices.SortFunc(out, func(a, b Object) int { return newest(a.Key, b.Key) })
	return out, nil
}

func PeekDB(ctx context.Context, b Bucket, key []byte, name string) (dbbackup.Manifest, error) {
	objKey := DBKey(name)
	rc, err := b.Get(ctx, objKey)
	if err != nil {
		return dbbackup.Manifest{}, err
	}
	defer rc.Close()
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		pw.CloseWithError(DecryptObject(pw, rc, key, objKey))
	}()
	m, err := dbbackup.ReadManifest(pr)
	pr.Close()
	<-done
	if err != nil {
		return dbbackup.Manifest{}, err
	}
	if err := CheckDBManifest(name, m); err != nil {
		return dbbackup.Manifest{}, err
	}
	return m, nil
}

const dbChoices = 3

// ChooseDB refuses a fresh-install newest bundle when older bundles contain more data; legacy bundles without counts are treated conservatively.
func ChooseDB(ctx context.Context, b Bucket, key []byte) (string, dbbackup.Manifest, error) {
	bundles, err := ListDB(ctx, b)
	if err != nil {
		return "", dbbackup.Manifest{}, err
	}
	if len(bundles) == 0 {
		return "", dbbackup.Manifest{}, errors.New("the bucket holds no database bundle")
	}
	newest := bundles[0].Key
	m, err := PeekDB(ctx, b, key, newest)
	if err != nil {
		return "", dbbackup.Manifest{}, fmt.Errorf("%s: %w", newest, err)
	}
	if !m.Counts.Fresh() {
		return newest, m, nil
	}
	var older []string
	for _, o := range bundles[1:] {
		om, err := PeekDB(ctx, b, key, o.Key)
		if err != nil {
			return "", dbbackup.Manifest{}, fmt.Errorf("%s: %w", o.Key, err)
		}
		if c := om.Counts; c == nil || c.Users > m.Counts.Users || c.Servers > m.Counts.Servers {
			older = append(older, fmt.Sprintf("%s (%s)", o.Key, c))
			if len(older) == dbChoices {
				break
			}
		}
	}
	if len(older) == 0 {
		return newest, m, nil
	}
	return "", dbbackup.Manifest{}, fmt.Errorf("the newest bundle %s holds %s, like the database a rebuilt host backs up before its restore; "+
		"enter an older one as the database backup (List bucket contents on the off-site copy card shows all of them): %s", newest, m.Counts, strings.Join(older, ", "))
}

func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
