package offsite

// Upload contexts are content-addressed and retained with historical indexes so an empty rebuilt volume cannot immediately prune recovery copies.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	uploadsDir     = "uploads/"
	uploadBlobsDir = uploadsDir + "blobs/"
	uploadIndexDir = uploadsDir + "index/"

	UploadContextFile = "context.tar.gz"
)

var uploadIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,127}$`)

type UploadIndex struct {
	Created  time.Time                `json:"created"`
	Contexts map[string]UploadContext `json:"contexts"`
}

type UploadContext struct {
	Digest  string    `json:"digest"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`
}

func (x *UploadIndex) Bytes() int64 {
	var n int64
	for _, c := range x.Contexts {
		n += c.Size
	}
	return n
}

func (x *UploadIndex) Empty() bool { return len(x.Contexts) == 0 }

func (x *UploadIndex) String() string {
	return fmt.Sprintf("%d submission contexts, %s", len(x.Contexts), HumanBytes(x.Bytes()))
}

func (x *UploadIndex) objectKeys() []string {
	var keys []string
	for _, c := range x.Contexts {
		keys = append(keys, uploadBlobKey(c.Digest))
	}
	return keys
}

func newUploadIndex(at time.Time) *UploadIndex {
	return &UploadIndex{Created: at, Contexts: map[string]UploadContext{}}
}

func mergeUploads(into, later *UploadIndex) { maps.Copy(into.Contexts, later.Contexts) }

func uploadBlobKey(digest string) string {
	return uploadBlobsDir + strings.TrimPrefix(digest, "sha256:") + objExt
}

func (s *Syncer) syncUploads(ctx context.Context, res *Result, fail func(string, ...any)) {
	if s.UploadsDir == "" {
		return
	}
	remote, err := s.listSizes(ctx, uploadsDir)
	if err != nil {
		fail("list %s in the bucket: %v", uploadsDir, err)
		return
	}
	versions := UploadIndexes.stamps(remote, s.now())
	prev, damage, err := UploadIndexes.latest(ctx, s, versions, remote)
	if err != nil {
		fail("%v", err)
		return
	}
	if damage != nil {
		fail("%v; a new index takes its place", damage)
	}
	entries, err := os.ReadDir(s.UploadsDir)
	if err != nil {
		fail("read the uploads volume %s: %v", s.UploadsDir, err)
		return
	}
	next := newUploadIndex(s.now().UTC())
	// failed prevents pruning when the next index could omit unread or failed contexts.
	failed := damage != nil
	for _, e := range entries {
		id := e.Name()
		if !e.IsDir() || !uploadIDRE.MatchString(id) {
			continue
		}
		old, had := prev.Contexts[id]
		if ctx.Err() != nil {
			fail("stopped before the upload of %s: %v", id, ctx.Err())
			failed = true
			if had {
				next.Contexts[id] = old
			}
			continue
		}
		c, err := s.copyUpload(ctx, id, old, had, remote, res)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			fail("copy the upload of %s: %v", id, err)
			failed = true
			if had {
				next.Contexts[id] = old
			}
		default:
			next.Contexts[id] = c
		}
	}

	if len(versions) == 0 || damage != nil || !maps.EqualFunc(prev.Contexts, next.Contexts, sameContext) {
		if versions, err = UploadIndexes.record(ctx, s, versions, next, next.Created); err != nil {
			fail("write the uploads index: %v", err)
			return
		}
	}
	res.UploadIndex = versions[len(versions)-1]
	res.Uploads = len(next.Contexts)
	if !failed {
		res.UploadObjectsPruned = UploadIndexes.prune(ctx, s, versions, next, remote, fail)
	}
	res.RemoteUploadBytes = UploadIndexes.objectBytes(remote)
}

// copyUpload skips rehashing when size and modification time match the previous index.
func (s *Syncer) copyUpload(ctx context.Context, id string, old UploadContext, had bool, remote map[string]int64, res *Result) (UploadContext, error) {
	p := filepath.Join(s.UploadsDir, id, UploadContextFile)
	fi, err := os.Lstat(p)
	if err != nil {
		return UploadContext{}, err
	}
	if !fi.Mode().IsRegular() {
		return UploadContext{}, fmt.Errorf("%s is not a regular file", p)
	}
	c := UploadContext{Size: fi.Size(), ModTime: fi.ModTime().UTC()}
	if had && old.Size == c.Size && old.ModTime.Equal(c.ModTime) && remote[uploadBlobKey(old.Digest)] == SealedSize(old.Size) {
		return old, nil
	}
	if c.Digest, err = hashFile(p); err != nil {
		return UploadContext{}, err
	}
	key := uploadBlobKey(c.Digest)
	if remote[key] == SealedSize(c.Size) {
		return c, nil
	}
	f, err := os.Open(p)
	if err != nil {
		return UploadContext{}, err
	}
	defer f.Close()
	// Verify again while uploading to detect a context replaced after its digest was computed.
	if err := s.putStream(ctx, key, newDigestReader(f, c.Digest, c.Size), c.Size); err != nil {
		return UploadContext{}, err
	}
	remote[key] = SealedSize(c.Size)
	res.UploadsUploaded++
	res.BytesUploaded += c.Size
	s.logf("copied the upload of %s (%s)", id, HumanBytes(c.Size))
	return c, nil
}

func sameContext(a, b UploadContext) bool {
	return a.Digest == b.Digest && a.Size == b.Size && a.ModTime.Equal(b.ModTime)
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

type FetchUploadsResult struct {
	Written int
	Present int
	Bytes   int64
	FetchProblems
}

// FetchUploads verifies temporary files before rename; uid or gid -1 preserves caller ownership.
func FetchUploads(ctx context.Context, b Bucket, key []byte, x *UploadIndex, dir string, uid, gid int, log io.Writer) (FetchUploadsResult, error) {
	var res FetchUploadsResult
	for _, id := range slices.Sorted(maps.Keys(x.Contexts)) {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		c := x.Contexts[id]
		if !uploadIDRE.MatchString(id) {
			res.note(id, damaged("not a submission id"))
			continue
		}
		wrote, err := fetchUpload(ctx, b, key, id, c, dir, uid, gid)
		switch {
		case err != nil:
			res.note(id, err)
		case wrote:
			res.Written++
			res.Bytes += c.Size
			if log != nil {
				fmt.Fprintf(log, "felis offsite: restored the upload of %s (%s)\n", id, HumanBytes(c.Size))
			}
		default:
			res.Present++
		}
	}
	return res, res.outcome("submission uploads")
}

func fetchUpload(ctx context.Context, b Bucket, key []byte, id string, c UploadContext, dir string, uid, gid int) (bool, error) {
	sub := filepath.Join(dir, id)
	final := filepath.Join(sub, UploadContextFile)
	if fi, err := os.Lstat(final); err == nil && fi.Mode().IsRegular() && fi.Size() == c.Size {
		if d, err := hashFile(final); err == nil && d == c.Digest {
			return false, nil
		}
	}
	if err := os.MkdirAll(sub, 0o770); err != nil {
		return false, err
	}
	if err := chown(sub, uid, gid); err != nil {
		return false, err
	}
	rc, err := openSealed(ctx, b, key, uploadBlobKey(c.Digest))
	if err != nil {
		return false, err
	}
	defer rc.Close()
	tmp, err := os.CreateTemp(sub, UploadContextFile+".*.restore")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, newDigestReader(rc, c.Digest, c.Size))
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o660)
	}
	if err == nil {
		err = chown(tmp.Name(), uid, gid)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), final)
	}
	return err == nil, err
}

func chown(p string, uid, gid int) error {
	if uid < 0 && gid < 0 {
		return nil
	}
	return os.Lchown(p, uid, gid)
}
