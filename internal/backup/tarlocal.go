package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/safeopen"
)

const (
	MaxArchiveBytes int64 = 16 << 40 // 16 TiB
	// maxArchiveEntries bounds the path set a restore keeps in memory.
	maxArchiveEntries = 2_000_000
)

// ErrTooManyEntries means a world holds more files than a restore could put back.
var ErrTooManyEntries = fmt.Errorf("backup: more than %d files and folders", maxArchiveEntries)

func limitPlusOne(remaining int64) int64 {
	if remaining == math.MaxInt64 {
		return math.MaxInt64
	}
	return remaining + 1
}

type TarLocal struct {
	BackupRoot      string
	Resolve         PVCResolver
	Now             func() time.Time
	MaxRestoreBytes int64
	// MinFree is the share of the disk that Archive leaves free.
	MinFree float64
	// Own, when set, receives every file and directory a restore writes.
	Own Owner
	// ReadBack compares every restored file with the archive before the world may start.
	ReadBack bool
}

// Owner sets who owns name, a path inside root; uid and gid are the ones the archive recorded.
type Owner func(root *os.Root, name string, uid, gid int) error

func (t *TarLocal) maxRestoreBytes() int64 {
	if t.MaxRestoreBytes > 0 {
		return t.MaxRestoreBytes
	}
	return MaxArchiveBytes
}

func (t *TarLocal) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

const partialSuffix = ".partial"

var (
	archiveName = regexp.MustCompile(`^[^.].*-[0-9]+\.tar\.gz$`)
	partialName = regexp.MustCompile(`^\..*-[0-9]+\.tar\.gz\.partial$`)
)

// Archive syncs and verifies a hidden partial before final rename, then syncs the directory so incomplete writes never look finished.
func (t *TarLocal) Archive(ctx context.Context, server, pvc string) (Archived, error) {
	srcDir, err := t.Resolve(pvc)
	if err != nil {
		return Archived{}, err
	}
	if err := os.MkdirAll(t.BackupRoot, 0o750); err != nil {
		return Archived{}, fmt.Errorf("backup: mkdir backup root: %w", err)
	}
	name := fmt.Sprintf("%s-%d.tar.gz", server, t.now().UTC().UnixNano())
	dest := filepath.Join(t.BackupRoot, name)
	tmp := filepath.Join(t.BackupRoot, "."+name+partialSuffix)

	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return Archived{}, fmt.Errorf("backup: create archive: %w", err)
	}
	h := sha256.New()
	room := &Reserve{Dir: t.BackupRoot, MinFree: t.MinFree}
	st, err := writeTarGz(ctx, io.MultiWriter(room.Writer(f), h), srcDir, nil)
	if err == nil {
		if err = f.Sync(); err != nil {
			err = fmt.Errorf("backup: sync archive: %w", err)
		}
	}
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("backup: close archive: %w", cerr)
	}
	if err != nil {
		os.Remove(tmp)
		return Archived{}, err
	}
	sum := hex.EncodeToString(h.Sum(nil))

	entries, _, err := verifyArchive(ctx, tmp, sum, t.maxRestoreBytes(), nil)
	if err == nil && entries != st.entries {
		err = fmt.Errorf("%w: %s: %d entries read back, %d written", ErrCorrupt, tmp, entries, st.entries)
	}
	if err != nil {
		os.Remove(tmp)
		return Archived{}, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return Archived{}, fmt.Errorf("backup: name archive: %w", err)
	}
	if err := syncDir(t.BackupRoot); err != nil {
		os.Remove(dest)
		return Archived{}, fmt.Errorf("backup: sync backup root: %w", err)
	}
	info, err := os.Stat(dest)
	if err != nil {
		return Archived{}, fmt.Errorf("backup: stat archive: %w", err)
	}
	return Archived{Ref: ArchiveRef(dest), Size: info.Size(), SHA256: sum, Skipped: st.skipped, Software: WorldSoftware(srcDir)}, nil
}

func (t *TarLocal) Verify(ctx context.Context, ref ArchiveRef, want string) (string, error) {
	_, sum, err := verifyArchive(ctx, string(ref), want, t.maxRestoreBytes(), nil)
	return sum, err
}

// sourceReader keeps the first read error, which says nothing about the contents.
type sourceReader struct {
	r   io.Reader
	err error
}

func (s *sourceReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if s.err == nil && err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}

// verifyArchive checks the gzip stream, the tar entries and the optional digest, and keeps open, read and cancellation errors distinct from corruption.
func verifyArchive(ctx context.Context, p, want string, maxBytes int64, visit func(rel string, size int64)) (int, string, error) {
	if maxBytes <= 0 {
		maxBytes = MaxArchiveBytes
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, "", fmt.Errorf("%w: %s is missing", ErrCorrupt, p)
	}
	if err != nil {
		return 0, "", fmt.Errorf("backup: open archive: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	src := &sourceReader{r: f}
	raw := io.TeeReader(src, h)
	corrupt := func(err error) (int, string, error) {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		if src.err != nil {
			return 0, "", fmt.Errorf("backup: read archive: %w", src.err)
		}
		return 0, "", fmt.Errorf("%w: %s: %w", ErrCorrupt, p, err)
	}

	gz, err := gzip.NewReader(raw)
	if err != nil {
		return corrupt(err)
	}
	tr := tar.NewReader(gz)
	entries := 0
	remaining := maxBytes
	for {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return corrupt(err)
		}
		if entries >= maxArchiveEntries {
			return 0, "", ErrTooManyEntries
		}
		rel, err := cleanTarRel(hdr.Name)
		if err != nil {
			return corrupt(err)
		}
		n, err := io.Copy(io.Discard, io.LimitReader(tr, limitPlusOne(remaining)))
		if err != nil {
			return corrupt(err)
		}
		if n > remaining {
			return corrupt(fmt.Errorf("decompressed size exceeds limit (%d bytes)", maxBytes))
		}
		remaining -= n
		entries++
		if visit != nil && hdr.Typeflag == tar.TypeReg {
			visit(rel, n)
		}
	}
	// Read past the tar end marker to verify the gzip trailer CRC and length.
	n, err := io.Copy(io.Discard, io.LimitReader(gz, limitPlusOne(remaining)))
	if err != nil {
		return corrupt(err)
	}
	if n > remaining {
		return corrupt(fmt.Errorf("decompressed size exceeds limit (%d bytes)", maxBytes))
	}
	if err := gz.Close(); err != nil {
		return corrupt(err)
	}
	if _, err := io.Copy(io.Discard, raw); err != nil {
		return corrupt(err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if want != "" && sum != want {
		return 0, sum, fmt.Errorf("%w: %s: sha256 %s, recorded %s", ErrCorrupt, p, sum, want)
	}
	return entries, sum, nil
}

// Sweep only touches recognized top-level archive names; age thresholds must allow active writes and delayed row inserts to finish.
func (t *TarLocal) Sweep(ctx context.Context, live func(ArchiveRef) bool, partialBefore, orphanBefore time.Time) (Swept, error) {
	var out Swept
	ents, err := os.ReadDir(t.BackupRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("backup: list backup root: %w", err)
	}
	var errs []error
	for _, e := range ents {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		name := e.Name()
		if !e.Type().IsRegular() {
			continue
		}
		p := filepath.Join(t.BackupRoot, name)
		cutoff := partialBefore
		switch {
		case partialName.MatchString(name):
		case archiveName.MatchString(name):
			if live(ArchiveRef(p)) {
				continue
			}
			cutoff = orphanBefore
		default:
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(partialBefore) {
			continue
		}
		if !info.ModTime().Before(cutoff) {
			out.Orphans = append(out.Orphans, p)
			out.OrphanBytes += info.Size()
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		out.Removed = append(out.Removed, p)
	}
	return out, errors.Join(errs...)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}

func (t *TarLocal) Restore(ctx context.Context, ref ArchiveRef, targetPVC string) error {
	return t.RestoreVerified(ctx, ref, targetPVC, "")
}

func (t *TarLocal) RestoreVerified(ctx context.Context, ref ArchiveRef, targetPVC, wantSHA256 string) error {
	dstDir, err := t.Resolve(targetPVC)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o750); err != nil {
		return fmt.Errorf("backup: mkdir restore target: %w", err)
	}
	root, err := os.OpenRoot(dstDir)
	if err != nil {
		return fmt.Errorf("backup: open restore target: %w", err)
	}
	defer root.Close()
	maxBytes := t.maxRestoreBytes()
	growth := restoreGrowth{root: root}
	if _, _, err := verifyArchive(ctx, string(ref), wantSHA256, maxBytes, growth.add); err != nil {
		return err
	}
	if err := checkRestoreRoom(dstDir, growth.peak); err != nil {
		return err
	}
	var room *Reserve
	if growth.peak > 0 {
		room = &Reserve{Dir: dstDir, MinFree: restoreReserve}
	}

	f, err := os.Open(string(ref))
	if err != nil {
		return fmt.Errorf("backup: open archive: %w", err)
	}
	defer f.Close()

	own := t.Own
	if own == nil {
		own = func(*os.Root, string, int, int) error { return nil }
	}
	if err := markRestoreIncomplete(root, dstDir); err != nil {
		return err
	}
	keep, dirs, err := readTarGz(ctx, f, root, maxBytes, room, own)
	if err != nil {
		return err
	}
	_, archivedHalfRestored := keep[IncompleteRestoreMarker]
	keep[IncompleteRestoreMarker] = struct{}{}
	if err := pruneToManifest(root, keep); err != nil {
		return err
	}
	if err := restoreDirMeta(root, dirs, own); err != nil {
		return err
	}
	// The marker may only disappear once the restored files would survive a power cut.
	if err := syncFilesystem(root); err != nil {
		return fmt.Errorf("backup: sync restored world: %w", err)
	}
	if t.ReadBack {
		if err := verifyRestored(ctx, string(ref), root); err != nil {
			return fmt.Errorf("backup: read the restored world back: %w", err)
		}
	}
	if archivedHalfRestored {
		return nil
	}
	if err := root.Remove(IncompleteRestoreMarker); err != nil {
		return fmt.Errorf("backup: clear restore marker: %w", err)
	}
	return syncDir(dstDir)
}

// IncompleteRestoreMarker sits at the world root while a restore overwrites it, so a world left half-restored refuses to start.
const IncompleteRestoreMarker = ".felis-restore-incomplete"

func markRestoreIncomplete(root *os.Root, dir string) error {
	if err := root.WriteFile(IncompleteRestoreMarker, []byte("a restore is overwriting this world\n"), 0o644); err != nil {
		return fmt.Errorf("backup: mark restore in progress: %w", err)
	}
	return syncDir(dir)
}

// pruneToManifest preserves the mount root, top-level lost+found and ancestors of every kept archive entry.
func pruneToManifest(root *os.Root, keep map[string]struct{}) error {
	return safeopen.Walk(root, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if rel == "lost+found" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if _, ok := keep[rel]; ok {
			return nil
		}
		if err := root.RemoveAll(filepath.FromSlash(rel)); err != nil {
			return fmt.Errorf("backup: prune stale entry %q: %w", rel, err)
		}
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
}

func (t *TarLocal) Delete(_ context.Context, ref ArchiveRef) error {
	if err := os.Remove(string(ref)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("backup: delete archive: %w", err)
	}
	return nil
}

type tarStats struct {
	entries  int
	skipped  []string
	withheld []string
}

func writeTarRegularFile(root *os.Root, tw *tar.Writer, rel, name string, info os.FileInfo, mode int64, filter Filter, st *tarStats) error {
	var rewrite func([]byte) []byte
	if filter != nil {
		var withhold bool
		if withhold, rewrite = filter(name, info); withhold {
			st.withheld = append(st.withheld, name)
			return nil
		}
	}
	if rewrite != nil {
		content, ok, err := readRewritable(root, rel)
		if err != nil {
			return err
		}
		if !ok {
			st.withheld = append(st.withheld, name)
			return nil
		}
		content = rewrite(content)
		hdr := &tar.Header{Name: name, Mode: mode, ModTime: info.ModTime(), Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := tw.Write(content); err != nil {
			return err
		}
		st.entries++
		return nil
	}
	src, _, err := safeopen.Regular(root, rel)
	if err != nil {
		return err
	}
	defer src.Close()
	hdr := &tar.Header{Name: name, Mode: mode, ModTime: info.ModTime(), Size: info.Size(), Typeflag: tar.TypeReg}
	recordOwner(hdr, info)
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := io.Copy(tw, src); err != nil {
		return err
	}
	st.entries++
	return nil
}

func recordOwner(hdr *tar.Header, info fs.FileInfo) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		hdr.Uid, hdr.Gid = int(st.Uid), int(st.Gid)
	}
}

// writeTarGz preserves modes and times while stripping special bits, keeps links only without a filter, and reports skipped unsupported entries.
func writeTarGz(ctx context.Context, w io.Writer, srcDir string, filter Filter) (tarStats, error) {
	var st tarStats
	root, err := os.OpenRoot(srcDir)
	if err != nil {
		return st, fmt.Errorf("backup: open source root: %w", err)
	}
	defer root.Close()

	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)

	err = safeopen.Walk(root, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if rel == "." {
			return nil
		}
		// An archive without a filter is a backup, and a restore stops at this number.
		if filter == nil && st.entries >= maxArchiveEntries {
			return ErrTooManyEntries
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := int64(info.Mode().Perm())
		switch {
		case d.IsDir():
			hdr := &tar.Header{Name: rel + "/", Mode: mode, ModTime: info.ModTime(), Typeflag: tar.TypeDir}
			recordOwner(hdr, info)
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			st.entries++
			return nil
		case d.Type().IsRegular():
			return writeTarRegularFile(root, tw, filepath.FromSlash(rel), rel, info, mode, filter, &st)
		case filter == nil && d.Type() == fs.ModeSymlink:
			target, err := root.Readlink(filepath.FromSlash(rel))
			if err != nil {
				return err
			}
			hdr := &tar.Header{Name: rel, Linkname: target, Mode: mode, ModTime: info.ModTime(), Typeflag: tar.TypeSymlink}
			recordOwner(hdr, info)
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			st.entries++
			return nil
		default:
			st.skipped = append(st.skipped, rel)
			return nil
		}
	})
	if err != nil {
		return st, fmt.Errorf("backup: tar walk: %w", err)
	}
	if err := tw.Close(); err != nil {
		return st, fmt.Errorf("backup: close tar: %w", err)
	}
	if err := gz.Close(); err != nil {
		return st, fmt.Errorf("backup: close gzip: %w", err)
	}
	return st, nil
}

// Apply directory metadata only after all extraction and pruning writes finish.
type dirMeta struct {
	rel      string
	mode     fs.FileMode
	mtime    time.Time
	uid, gid int
}

// cleanTarRel keeps names byte for byte, including backslashes and bytes that are not UTF-8.
func cleanTarRel(name string) (string, error) {
	cleaned := path.Clean(name)
	if !filepath.IsLocal(cleaned) {
		return "", fmt.Errorf("backup: archive entry escapes target: %q", name)
	}
	return cleaned, nil
}

// ensureRootDir creates rel and its parents inside root, replacing any pre-existing symlinks or non-directories along the path.
func ensureRootDir(root *os.Root, rel string, own Owner) error {
	if rel == "" || rel == "." {
		return nil
	}
	cur := ""
	for _, seg := range strings.Split(rel, "/") {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		native := filepath.FromSlash(cur)
		info, err := root.Lstat(native)
		if err == nil {
			if info.IsDir() {
				continue
			}
			if err := root.Remove(native); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := root.Mkdir(native, 0o750); err != nil {
			return err
		}
		if err := own(root, native, 0, 0); err != nil {
			return err
		}
	}
	return nil
}

func extractTarReg(root *os.Root, rel string, hdr *tar.Header, tr *tar.Reader, remaining *int64, maxBytes int64, room *Reserve, own Owner) error {
	if err := ensureRootDir(root, path.Dir(rel), own); err != nil {
		return err
	}
	native := filepath.FromSlash(rel)
	// Writing into an existing file would also change every other hard link to it.
	if err := root.RemoveAll(native); err != nil {
		return err
	}
	out, err := root.OpenFile(native, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(room.Writer(out), io.LimitReader(tr, limitPlusOne(*remaining)))
	if err != nil {
		out.Close()
		return err
	}
	if n > *remaining {
		out.Close()
		_ = root.Remove(native)
		return fmt.Errorf("backup: decompressed size exceeds limit (%d bytes)", maxBytes)
	}
	*remaining -= n
	// Chmod on the open handle because umask filters creation permissions.
	if err := out.Chmod(fs.FileMode(hdr.Mode).Perm()); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := own(root, native, hdr.Uid, hdr.Gid); err != nil {
		return err
	}
	if recordedTime(hdr.ModTime) {
		if err := root.Chtimes(native, hdr.ModTime, hdr.ModTime); err != nil {
			return err
		}
	}
	return nil
}

// extractTarLink recreates a link with any target, because root follows none that leads out of it.
func extractTarLink(root *os.Root, rel string, hdr *tar.Header, own Owner) error {
	if rel == "." {
		return fmt.Errorf("backup: archive link targets root: %q", hdr.Name)
	}
	if err := ensureRootDir(root, path.Dir(rel), own); err != nil {
		return err
	}
	native := filepath.FromSlash(rel)
	if err := root.RemoveAll(native); err != nil {
		return err
	}
	if err := root.Symlink(hdr.Linkname, native); err != nil {
		return err
	}
	return own(root, native, hdr.Uid, hdr.Gid)
}

// readTarGz returns an incomplete keep-set on failure; never prune from it, and apply directory metadata only after extraction.
func readTarGz(ctx context.Context, r io.Reader, root *os.Root, maxBytes int64, room *Reserve, own Owner) (map[string]struct{}, []dirMeta, error) {
	if maxBytes <= 0 {
		maxBytes = MaxArchiveBytes
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, nil, fmt.Errorf("backup: open gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	keep := make(map[string]struct{})
	var dirs []dirMeta
	remaining := maxBytes
	entries := 0
	for {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return keep, dirs, nil
		}
		if err != nil {
			return nil, nil, fmt.Errorf("backup: read tar: %w", err)
		}
		if entries >= maxArchiveEntries {
			return nil, nil, ErrTooManyEntries
		}
		entries++

		rel, err := cleanTarRel(hdr.Name)
		if err != nil {
			return nil, nil, err
		}

		mode := fs.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if rel == "." {
				continue
			}
			if err := ensureRootDir(root, rel, own); err != nil {
				return nil, nil, err
			}
			rememberKept(keep, rel)
			dirs = append(dirs, dirMeta{rel: filepath.FromSlash(rel), mode: mode, mtime: hdr.ModTime, uid: hdr.Uid, gid: hdr.Gid})
		case tar.TypeReg:
			if rel == "." {
				return nil, nil, fmt.Errorf("backup: archive regular entry targets root: %q", hdr.Name)
			}
			if err := extractTarReg(root, rel, hdr, tr, &remaining, maxBytes, room, own); err != nil {
				return nil, nil, err
			}
			rememberKept(keep, rel)
		case tar.TypeSymlink:
			if err := extractTarLink(root, rel, hdr, own); err != nil {
				return nil, nil, err
			}
			rememberKept(keep, rel)
		default:
		}
	}
}

// restoreDirMeta visits deepest directories first so parent timestamps survive child updates.
func restoreDirMeta(root *os.Root, dirs []dirMeta, own Owner) error {
	sort.SliceStable(dirs, func(i, j int) bool { return len(dirs[i].rel) > len(dirs[j].rel) })
	for _, d := range dirs {
		if err := own(root, d.rel, d.uid, d.gid); err != nil {
			return fmt.Errorf("backup: restore owner of %s: %w", d.rel, err)
		}
		if err := root.Chmod(d.rel, d.mode); err != nil {
			return fmt.Errorf("backup: restore mode of %s: %w", d.rel, err)
		}
		if recordedTime(d.mtime) {
			if err := root.Chtimes(d.rel, d.mtime, d.mtime); err != nil {
				return fmt.Errorf("backup: restore time of %s: %w", d.rel, err)
			}
		}
	}
	return nil
}

// recordedTime ignores epoch timestamps from archives that predate modification-time recording.
func recordedTime(t time.Time) bool { return t.Unix() > 0 }

// rememberKept includes parent directories even when the archive lacks explicit directory entries.
func rememberKept(keep map[string]struct{}, name string) {
	rel := path.Clean(strings.TrimSuffix(name, "/"))
	for rel != "." && rel != "/" && rel != "" {
		keep[rel] = struct{}{}
		rel = path.Dir(rel)
	}
}
