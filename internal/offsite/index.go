package offsite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	indexExt         = ".json" + objExt
	indexStampLayout = "20060102T150405Z"
)

// IndexHistory is how long replaced index versions and their objects stay, so a rebuilt, still empty host cannot prune the copies it needs.
const IndexHistory = 14 * 24 * time.Hour

// ErrNoUploadIndex means no sync has copied an uploads volume, as on a platform where nothing was ever uploaded.
var ErrNoUploadIndex = errors.New("the bucket holds no uploads index: no sync has copied the uploads volume yet")

var (
	ImageIndexes = IndexKind[*ImageIndex]{
		name: "registry index", dir: imageIndexDir, objects: []string{imageBlobsDir, imageManifestsDir},
		maxBytes: 64 << 20, empty: newImageIndex,
		missing: errors.New("the bucket holds no registry index: no sync has copied images yet"),
	}
	UploadIndexes = IndexKind[*UploadIndex]{
		name: "uploads index", dir: uploadIndexDir, objects: []string{uploadBlobsDir},
		maxBytes: 16 << 20, empty: newUploadIndex, missing: ErrNoUploadIndex,
	}
)

// Index is one version of the list of objects a sync copied.
type Index interface {
	Empty() bool
	String() string
	objectKeys() []string
}

// IndexKind reads and writes the versions of one index in the bucket.
type IndexKind[T Index] struct {
	name     string
	dir      string
	objects  []string // key prefixes of the objects the index refers to
	maxBytes int64
	empty    func(at time.Time) T
	missing  error
}

func (k IndexKind[T]) key(stamp string) string { return k.dir + stamp + indexExt }

// stamps returns the versions among the keys, oldest first.
func (k IndexKind[T]) stamps(keys map[string]int64) []string {
	var out []string
	for key := range keys {
		stamp, isIndex := strings.CutPrefix(key, k.dir)
		stamp, isJSON := strings.CutSuffix(stamp, indexExt)
		if _, err := time.Parse(indexStampLayout, stamp); isIndex && isJSON && err == nil {
			out = append(out, stamp)
		}
	}
	slices.Sort(out)
	return out
}

// Versions lists the versions in the bucket, oldest first.
func (k IndexKind[T]) Versions(ctx context.Context, b Bucket) ([]string, error) {
	objs, err := b.List(ctx, k.dir)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]int64, len(objs))
	for _, o := range objs {
		keys[o.Key] = o.Size
	}
	return k.stamps(keys), nil
}

func (k IndexKind[T]) Load(ctx context.Context, b Bucket, sealKey []byte, stamp string) (T, error) {
	x := k.empty(time.Time{})
	raw, err := getSealed(ctx, b, sealKey, k.key(stamp), k.maxBytes)
	if err != nil {
		return x, err
	}
	if err := json.Unmarshal(raw, x); err != nil {
		return x, fmt.Errorf("%s %s: %w", k.name, stamp, err)
	}
	return x, nil
}

// Choose loads version at, or the newest one unless it is empty while older versions hold data: a rebuilt host records that before its restore.
func (k IndexKind[T]) Choose(ctx context.Context, b Bucket, sealKey []byte, at string) (string, T, error) {
	var none T
	versions, err := k.Versions(ctx, b)
	if err != nil {
		return "", none, err
	}
	if len(versions) == 0 {
		return "", none, k.missing
	}
	if at != "" {
		if !slices.Contains(versions, at) {
			return "", none, fmt.Errorf("the bucket holds no %s %s; it holds %s", k.name, at, strings.Join(versions, ", "))
		}
		x, err := k.Load(ctx, b, sealKey, at)
		return at, x, err
	}
	newest := versions[len(versions)-1]
	x, err := k.Load(ctx, b, sealKey, newest)
	if err != nil || !x.Empty() {
		return newest, x, err
	}
	var older []string
	for _, v := range slices.Backward(versions[:len(versions)-1]) {
		o, err := k.Load(ctx, b, sealKey, v)
		if err != nil {
			return "", none, err
		}
		if !o.Empty() {
			older = append(older, fmt.Sprintf("%s (%s)", v, o))
		}
	}
	if len(older) == 0 {
		return newest, x, nil
	}
	return "", none, fmt.Errorf("the newest %s %s is empty, which is what a rebuilt host records before its restore; pick the state to restore with -at: %s",
		k.name, newest, strings.Join(older, ", "))
}

// latest loads the newest of versions, or an empty index when there is none.
func (k IndexKind[T]) latest(ctx context.Context, s *Syncer, versions []string) (T, error) {
	if len(versions) == 0 {
		return k.empty(time.Time{}), nil
	}
	newest := versions[len(versions)-1]
	x, err := k.Load(ctx, s.Bucket, s.Key, newest)
	if err != nil {
		return x, fmt.Errorf("read the %s %s from the bucket: %w", k.name, newest, err)
	}
	return x, nil
}

// record writes x as the newest version and returns the versions the bucket then holds.
func (k IndexKind[T]) record(ctx context.Context, s *Syncer, versions []string, x T, at time.Time) ([]string, error) {
	raw, err := json.Marshal(x)
	if err != nil {
		return nil, err
	}
	stamp := at.Format(indexStampLayout)
	if err := s.putBytes(ctx, k.key(stamp), raw); err != nil {
		return nil, err
	}
	s.logf("recorded %s %s: %s", k.name, stamp, x)
	if slices.Contains(versions, stamp) {
		return versions, nil
	}
	return append(versions, stamp), nil
}

// prune removes the versions replaced before IndexHistory and the objects that no remaining version refers to, and returns how many it removed.
func (k IndexKind[T]) prune(ctx context.Context, s *Syncer, versions []string, newest T, remote map[string]int64, fail func(string, ...any)) int {
	keep, drop := retire(versions, s.now().Add(-IndexHistory))
	live := map[string]bool{}
	mark := func(x T) {
		for _, key := range x.objectKeys() {
			live[key] = true
		}
	}
	mark(newest)
	for _, v := range keep {
		x, err := k.Load(ctx, s.Bucket, s.Key, v)
		if err != nil {
			fail("read the %s %s from the bucket: %v; nothing pruned", k.name, v, err)
			return 0
		}
		mark(x)
	}
	pruned := 0
	for _, v := range drop {
		if err := s.Bucket.Remove(ctx, k.key(v)); err != nil {
			fail("prune %s %s: %v", k.name, v, err)
			return pruned
		}
		delete(remote, k.key(v))
		pruned++
	}
	for _, key := range slices.Sorted(maps.Keys(remote)) {
		if !k.isObject(key) || live[key] {
			continue
		}
		if err := s.Bucket.Remove(ctx, key); err != nil {
			fail("prune %s: %v", key, err)
			continue
		}
		delete(remote, key)
		pruned++
	}
	return pruned
}

func (k IndexKind[T]) isObject(key string) bool {
	return slices.ContainsFunc(k.objects, func(dir string) bool { return strings.HasPrefix(key, dir) })
}

// objectBytes adds up the objects of this kind among the keys.
func (k IndexKind[T]) objectBytes(remote map[string]int64) int64 {
	var n int64
	for key, size := range remote {
		if k.isObject(key) {
			n += size
		}
	}
	return n
}

// retire splits all versions but the newest by whether their successor replaced them before cutoff.
func retire(versions []string, cutoff time.Time) (keep, drop []string) {
	for i := range len(versions) - 1 {
		replaced, err := time.Parse(indexStampLayout, versions[i+1])
		if err == nil && replaced.Before(cutoff) {
			drop = append(drop, versions[i])
		} else {
			keep = append(keep, versions[i])
		}
	}
	return keep, drop
}
