package fileedit

import (
	"errors"
	"io"
	"io/fs"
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
	// The sample is stored in an annotation, whose length is bounded.
	maxStagedOps = 16
	// The usage counts at least this much per entry, so the storage quota also bounds how many files a world holds.
	diskUsageEntryBytes = 4096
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
	counted int64
	// partial is set when a limit left entries uncounted, which makes used a lower bound.
	partial bool
	// closed counts the entries the game user may not open, whose contents are missing from used.
	closed    int
	leftovers []string
	// deletions are the hidden folders whose contents were being deleted when the scan met them.
	deletions []string
	// staged holds the bytes that running operations have added in their temporary entries, by the random suffix of the entry's name.
	staged map[string]int64
	// staging is the suffix of the temporary entry being read, empty outside of one.
	staging string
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
	used := max(scan.used, scan.counted*diskUsageEntryBytes)
	return Result{UsedBytes: &used, Truncated: scan.partial, Closed: scan.closed, Leftovers: scan.leftovers, Deletions: scan.deletions, Staged: scan.staged}
}

func measureDiskUsage(r *os.Root, maxEntries int, deadline time.Time) (*diskUsageScan, error) {
	scan := &diskUsageScan{started: time.Now(), deadline: deadline, remaining: maxEntries, seen: make(map[diskInode]struct{}), staged: map[string]int64{}}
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
	s.counted++
	return true, nil
}

// walk tolerates entries that come and go during the scan and counts a folder closed to the game user without its contents, so that deleting files can still clear a full volume.
func (s *diskUsageScan) walk(dir *os.File) error {
	for {
		entries, readErr := dir.ReadDir(diskUsageReadBatch)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		for _, entry := range entries {
			err := s.visit(dir, entry.Name())
			switch {
			case err == nil, errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ELOOP):
			case errors.Is(err, fs.ErrPermission):
				s.closed++
			default:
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
	defer func(outer string) { s.staging = outer }(s.staging)
	s.enterStaging(name, stat)
	if counted {
		s.addStaged(stat)
	}
	if !counted || stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil
	}
	if isBeingDeleted(name) {
		s.noteDeletion(name)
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

// enterStaging notes whose new files name holds; the files an operation replaces wait in "old" and are no growth.
func (s *diskUsageScan) enterStaging(name string, stat unix.Stat_t) {
	switch {
	case isPartialFile(name), hasRandomSuffix(name, unzipTempPrefix):
		s.staging = ""
		if !s.outlived(stat) {
			s.staging = name[len(name)-stagingSuffixLen:]
		}
	case name == "old" && len(s.folders) > 0 && IsTemporary(s.folders[len(s.folders)-1]):
		s.staging = ""
	}
}

// addStaged counts a new file's data up to its allocated space and takes the space that XFS reserves past the end of a growing file out of used.
func (s *diskUsageScan) addStaged(stat unix.Stat_t) {
	allocated, block := stat.Blocks*512, max(int64(stat.Blksize), 1)
	size := min(stat.Size, allocated)
	if s.staging == "" || size <= 0 || stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return
	}
	s.used -= max(allocated-(size+block-1)/block*block, 0)
	if _, ok := s.staged[s.staging]; ok || len(s.staged) < maxStagedOps {
		s.staged[s.staging] += size
	}
}

// outlived reports a temporary entry older than any file operation can run.
func (s *diskUsageScan) outlived(stat unix.Stat_t) bool {
	return s.started.Sub(time.Unix(stat.Mtim.Unix())) > stagingMaxAge
}

// noteDeletion leaves out a folder inside another temporary entry, which goes together with that one.
func (s *diskUsageScan) noteDeletion(name string) {
	parent := strings.Join(s.folders, "/")
	at := shownName(path.Join(parent, name))
	if len(s.deletions) < maxLeftoverDirs && len(at) <= unix.PathMax && !InternalPath(parent) {
		s.deletions = append(s.deletions, at)
	}
}

// noteLeftover records the folder of a temporary entry whose file operation died, unless an administrator has to recover it.
func (s *diskUsageScan) noteLeftover(dir *os.File, name string, stat unix.Stat_t) {
	if !s.outlived(stat) || len(s.leftovers) >= maxLeftoverDirs {
		return
	}
	at := shownName(path.Clean(strings.Join(s.folders, "/")))
	// The sweep Job takes these paths as arguments, so their length is bounded.
	if len(at) > unix.PathMax || slices.Contains(s.leftovers, at) {
		return
	}
	var marker unix.Stat_t
	if isBeingDeleted(name) || unix.Fstatat(int(dir.Fd()), path.Join(name, recoveryMarker), &marker, unix.AT_SYMLINK_NOFOLLOW) != nil {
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
