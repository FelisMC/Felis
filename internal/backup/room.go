package backup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// MinFreeAfter protects node headroom on the disk shared by archives, worlds and the database.
const MinFreeAfter = 0.10

// restoreReserve stops a restore that other writers left without room, above the 5% at which k3s evicts pods.
const restoreReserve = 0.07

var ErrNoRoom = errors.New("backup: not enough free disk")

// CheckRoom uses uncompressed world size as a conservative bound and measures the nearest existing archive parent.
func CheckRoom(archiveDir, srcDir string, minFree float64) error {
	dir := archiveDir
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return fmt.Errorf("backup: no existing directory above %s", archiveDir)
		}
		dir = parent
	}
	avail, total, err := diskSpace(dir)
	if err != nil {
		return err
	}
	if total == 0 {
		return nil
	}
	need, err := archivableSize(srcDir)
	if err != nil {
		return err
	}
	floor := uint64(float64(total) * minFree)
	if avail < need || avail-need < floor {
		return fmt.Errorf("%w: the world is %s and %s is free of %s, which would leave less than %.0f%% free",
			ErrNoRoom, byteSize(need), byteSize(avail), byteSize(total), minFree*100)
	}
	return nil
}

// CheckEntries refuses a world with more entries than a restore accepts.
func CheckEntries(srcDir string) error {
	_, err := archivableSize(srcDir)
	return err
}

func archivableSize(srcDir string) (uint64, error) {
	size, entries, err := treeSize(srcDir)
	if err != nil {
		return 0, err
	}
	if entries > maxArchiveEntries {
		return 0, ErrTooManyEntries
	}
	return size, nil
}

// reserveCheckEvery is how much is written before the free space is measured again.
const reserveCheckEvery = 64 << 20

// Reserve stops its writers with ErrNoRoom once the disk of Dir has no more than the share MinFree left, however many processes fill it.
type Reserve struct {
	Dir       string
	MinFree   float64
	unchecked int64
}

// Writer returns w itself for a nil Reserve.
func (r *Reserve) Writer(w io.Writer) io.Writer {
	if r == nil {
		return w
	}
	return reservedWriter{r, w}
}

type reservedWriter struct {
	reserve *Reserve
	w       io.Writer
}

func (w reservedWriter) Write(p []byte) (int, error) {
	if err := w.reserve.take(int64(len(p))); err != nil {
		return 0, err
	}
	return w.w.Write(p)
}

func (r *Reserve) take(n int64) error {
	if r.unchecked < n {
		avail, total, err := diskSpace(r.Dir)
		if err != nil {
			return err
		}
		if total == 0 {
			return nil
		}
		room := int64(avail) - int64(float64(total)*r.MinFree)
		if room < n {
			return fmt.Errorf("%w: only %s is still free of %s", ErrNoRoom, byteSize(avail), byteSize(total))
		}
		r.unchecked = min(room, max(n, reserveCheckEvery))
	}
	r.unchecked -= n
	return nil
}

// restoreGrowth follows how far a restore, which replaces files in archive order, raises the space the world takes.
type restoreGrowth struct {
	root      *os.Root
	now, peak int64
}

func (g *restoreGrowth) add(rel string, size int64) {
	g.now += wholeBlocks(size)
	if info, err := g.root.Lstat(rel); err == nil && info.Mode().IsRegular() {
		g.now -= wholeBlocks(info.Size())
	}
	g.peak = max(g.peak, g.now)
}

func wholeBlocks(size int64) int64 {
	const block = 4096
	return (size + block - 1) / block * block
}

func diskSpace(dir string) (avail, total uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, fmt.Errorf("backup: measure %s: %w", dir, err)
	}
	bsize := uint64(st.Bsize)
	return uint64(st.Bavail) * bsize, uint64(st.Blocks) * bsize, nil
}

func checkRestoreRoom(dir string, need int64) error {
	avail, total, err := diskSpace(dir)
	if err != nil {
		return err
	}
	return restoreFits(uint64(need), avail, total)
}

// restoreFits keeps MinFreeAfter of the disk free and always allows a restore that takes no additional space.
func restoreFits(need, avail, total uint64) error {
	if need == 0 || roomFor(need, avail, total) {
		return nil
	}
	return fmt.Errorf("backup: not enough free disk to restore: the world needs %s more and %s is free of %s, which would leave less than %.0f%% free; nothing was changed",
		byteSize(need), byteSize(avail), byteSize(total), MinFreeAfter*100)
}

func roomFor(need, avail, total uint64) bool {
	return avail >= need && avail-need >= uint64(float64(total)*MinFreeAfter)
}

// CheckDownloadRoom refuses a download that would leave less than MinFreeAfter of the disk free; a size of zero or less is unknown and passes.
func CheckDownloadRoom(dir string, size int64) error {
	if size <= 0 {
		return nil
	}
	avail, total, err := diskSpace(dir)
	if err != nil {
		return err
	}
	need := uint64(size)
	if roomFor(need, avail, total) {
		return nil
	}
	return fmt.Errorf("%w: it takes %s and %s is free of %s, which would leave less than %.0f%% free",
		ErrNoRoom, byteSize(need), byteSize(avail), byteSize(total), MinFreeAfter*100)
}

// treeSize leaves out files that disappear during the walk and stops counting above maxArchiveEntries.
func treeSize(dir string) (n uint64, entries int, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if p != dir && (d.IsDir() || d.Type().IsRegular()) {
			entries++
		}
		if entries > maxArchiveEntries {
			return fs.SkipAll
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		n += uint64(info.Size())
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("backup: measure the world: %w", err)
	}
	return n, entries, nil
}

func byteSize(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
