package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// MinFreeAfter protects node headroom on the disk shared by archives, worlds and the database.
const MinFreeAfter = 0.10

var ErrNoRoom = errors.New("backup: not enough free disk for the archive")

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
	need, err := treeBytes(srcDir)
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
	if need == 0 {
		return nil
	}
	floor := uint64(float64(total) * MinFreeAfter)
	if avail < need || avail-need < floor {
		return fmt.Errorf("backup: not enough free disk to restore: the world needs %s more and %s is free of %s, which would leave less than %.0f%% free; nothing was changed",
			byteSize(need), byteSize(avail), byteSize(total), MinFreeAfter*100)
	}
	return nil
}

// CheckDownloadRoom refuses a download that is larger than the free space; a size of zero or less is unknown and passes.
func CheckDownloadRoom(dir string, size int64) error {
	if size <= 0 {
		return nil
	}
	avail, _, err := diskSpace(dir)
	if err != nil {
		return err
	}
	if uint64(size) > avail {
		return fmt.Errorf("%w: it takes %s and %s is free", ErrNoRoom, byteSize(uint64(size)), byteSize(avail))
	}
	return nil
}

// treeBytes leaves out files that disappear during the walk.
func treeBytes(dir string) (uint64, error) {
	var n uint64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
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
		return 0, fmt.Errorf("backup: measure the world: %w", err)
	}
	return n, nil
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
