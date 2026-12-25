package fileedit

import (
	"errors"
	"io"
	"math"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	diskUsageMaxEntries = 10_000_000
	// Linux limits a path to 4096 bytes, so programs cannot reach folders nested deeper than this by path.
	diskUsageMaxDepth = 2048
	// Every open folder on the way down keeps one read batch in memory, which has to fit diskUsageMemory at full depth.
	diskUsageReadBatch   = 32
	diskUsageBatch       = 256
	diskUsagePause       = time.Millisecond
	diskUsageScanTimeout = 5 * time.Minute
	diskUsageJobDeadline = 6 * time.Minute
	diskUsageTimeout     = diskUsageScanTimeout + 45*time.Second
	diskUsageCPU         = "250m"
	diskUsageMemory      = "128Mi"
	maxLeftoverDirs      = 20
)

var (
	errDiskUsageLimit    = errors.New("disk usage sampling exceeded its limits")
	errDiskUsageBoundary = errors.New("disk usage sampling cannot cross a filesystem boundary")
	errDiskUsageOverflow = errors.New("disk usage exceeds the supported byte count")
)

type diskInode struct{ device, inode uint64 }

type diskUsageScan struct {
	started   time.Time
	deadline  time.Time
	device    uint64
	remaining int
	seen      map[diskInode]struct{}
	// folders are the names from the volume root to the folder being read.
	folders []string
	used    int64
	// partial is set when a limit left entries uncounted, which makes used a lower bound.
	partial   bool
	leftovers []string
}

func diskUsage(r *os.Root) Result {
	scan, err := measureDiskUsage(r, diskUsageMaxEntries, time.Now().Add(diskUsageScanTimeout))
	if err != nil {
		code := CodeBadPath
		if errors.Is(err, errDiskUsageLimit) || errors.Is(err, errDiskUsageOverflow) {
			code = CodeTooLarge
		}
		return Result{Code: code, Error: "the world could not be fully sampled: " + err.Error()}
	}
	return Result{UsedBytes: &scan.used, Truncated: scan.partial, Leftovers: scan.leftovers}
}

func measureDiskUsage(r *os.Root, maxEntries int, deadline time.Time) (*diskUsageScan, error) {
	scan := &diskUsageScan{started: time.Now(), deadline: deadline, remaining: maxEntries, seen: make(map[diskInode]struct{})}
	if err := scan.checkDeadline(); err != nil {
		return nil, err
	}
	dir, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &stat); err != nil {
		return nil, err
	}
	scan.device = uint64(stat.Dev)
	if _, err := scan.add(stat); err != nil {
		return nil, err
	}
	err = scan.walk(dir)
	if errors.Is(err, errDiskUsageLimit) {
		scan.partial = true
		return scan, nil
	}
	if err != nil {
		return nil, err
	}
	return scan, nil
}

func (s *diskUsageScan) checkDeadline() error {
	if !time.Now().Before(s.deadline) {
		return errDiskUsageLimit
	}
	return nil
}

// add reports false for an inode that is already counted, such as a folder moved during the scan.
func (s *diskUsageScan) add(stat unix.Stat_t) (bool, error) {
	if err := s.checkDeadline(); err != nil {
		return false, err
	}
	if s.remaining <= 0 {
		return false, errDiskUsageLimit
	}
	s.remaining--
	if uint64(stat.Dev) != s.device {
		return false, errDiskUsageBoundary
	}
	if stat.Nlink > 1 || stat.Mode&unix.S_IFMT == unix.S_IFDIR {
		key := diskInode{uint64(stat.Dev), uint64(stat.Ino)}
		if _, ok := s.seen[key]; ok {
			return false, nil
		}
		s.seen[key] = struct{}{}
	}
	// st_blocks counts allocated 512-byte units, including directory and link storage.
	if stat.Blocks < 0 || stat.Blocks > (math.MaxInt64-s.used)/512 {
		return false, errDiskUsageOverflow
	}
	s.used += stat.Blocks * 512
	return true, nil
}

// walk tolerates entries that come and go during the scan.
func (s *diskUsageScan) walk(dir *os.File) error {
	for {
		entries, readErr := dir.ReadDir(diskUsageReadBatch)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		for _, entry := range entries {
			if err := s.visit(dir, entry.Name()); err != nil && !errors.Is(err, unix.ENOENT) {
				return err
			}
			if s.remaining%diskUsageBatch == 0 {
				time.Sleep(diskUsagePause)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return s.checkDeadline()
		}
	}
}

func (s *diskUsageScan) visit(dir *os.File, name string) error {
	var stat unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	counted, err := s.add(stat)
	if err != nil {
		return err
	}
	if IsTemporary(name) {
		s.noteLeftover(dir, name, stat)
	}
	if !counted || stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil
	}
	if len(s.folders) >= diskUsageMaxDepth {
		s.partial = true
		return nil
	}
	s.folders = append(s.folders, name)
	err = s.walkChild(dir, name, stat)
	s.folders = s.folders[:len(s.folders)-1]
	return err
}

// noteLeftover records the folder of a temporary entry whose file operation died, unless an administrator has to recover it.
func (s *diskUsageScan) noteLeftover(dir *os.File, name string, stat unix.Stat_t) {
	if s.started.Sub(time.Unix(stat.Mtim.Unix())) <= stagingMaxAge || len(s.leftovers) >= maxLeftoverDirs {
		return
	}
	at := shownName(path.Clean(strings.Join(s.folders, "/")))
	// The sweep Job takes these paths as arguments, so their length is bounded.
	if len(at) > unix.PathMax || slices.Contains(s.leftovers, at) {
		return
	}
	var marker unix.Stat_t
	if unix.Fstatat(int(dir.Fd()), path.Join(name, recoveryMarker), &marker, unix.AT_SYMLINK_NOFOLLOW) != nil {
		s.leftovers = append(s.leftovers, at)
	}
}

func (s *diskUsageScan) walkChild(parent *os.File, name string, before unix.Stat_t) error {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), "world directory")
	defer dir.Close()
	var current unix.Stat_t
	if err := unix.Fstat(fd, &current); err != nil {
		return err
	}
	if before.Dev != current.Dev || before.Ino != current.Ino {
		if counted, err := s.add(current); err != nil || !counted {
			return err
		}
	}
	return s.walk(dir)
}
