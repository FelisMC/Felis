package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"felis.lolicon.best/internal/safeopen"
)

// The world is copied while saving is disabled and compressed after saving resumes, when the staging container exits.
func cmdStageWorld(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("stage-world", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "/live", "the world volume, mounted read-only")
	to := fs.String("to", "/world", "the scratch directory the archive step reads")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	started := time.Now()
	st, err := stageWorld(*from, *to)
	if err != nil {
		fmt.Fprintf(stderr, "felis stage-world: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "felis stage-world: copied %d files (%d bytes, %d cloned) in %s\n", st.files, st.bytes, st.cloned, time.Since(started).Round(time.Millisecond))
	return 0
}

type stageStats struct {
	files, cloned int
	bytes         int64
}

type stagedDir struct {
	path string
	mod  time.Time
}

// stageWorld copies regular files, directories and symlinks into the empty directory to.
func stageWorld(from, to string) (stageStats, error) {
	var st stageStats
	src, err := os.OpenRoot(from)
	if err != nil {
		return st, err
	}
	defer src.Close()
	present, err := os.ReadDir(to)
	if err != nil {
		return st, err
	}
	if len(present) > 0 {
		return st, fmt.Errorf("%s is not empty", to)
	}
	need, err := treeSize(src.FS())
	if err != nil {
		return st, err
	}
	if free, err := freeBytes(to); err == nil && free < need {
		return st, fmt.Errorf("the scratch space has %d bytes free and the world holds %d", free, need)
	}
	var dirs []stagedDir
	err = fs.WalkDir(src.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err == nil {
			err = stageEntry(src, rel, filepath.Join(to, filepath.FromSlash(rel)), d, &st, &dirs)
		}
		// A file gone since the listing is not part of the frozen world: the server only deletes while saving is on.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	if err != nil {
		return st, err
	}
	// Creating the children changed the directory times, so those go last.
	for _, d := range dirs {
		if err := os.Chtimes(d.path, d.mod, d.mod); err != nil {
			return st, err
		}
	}
	return st, nil
}

func stageEntry(src *os.Root, rel, dest string, d fs.DirEntry, st *stageStats, dirs *[]stagedDir) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	switch mode := info.Mode(); {
	case mode.IsDir():
		if rel != "." {
			if err := os.Mkdir(dest, mode.Perm()|0o700); err != nil {
				return err
			}
		}
		*dirs = append(*dirs, stagedDir{dest, info.ModTime()})
	case mode&fs.ModeSymlink != 0:
		target, err := src.Readlink(rel)
		if err != nil {
			return err
		}
		return os.Symlink(target, dest)
	case mode.IsRegular():
		return stageFile(src, rel, dest, st)
	}
	return nil
}

// stageFile copies as many bytes as the file held when it was opened, so one that keeps growing cannot fill the scratch space.
func stageFile(src *os.Root, rel, dest string, st *stageStats) error {
	in, info, err := safeopen.Regular(src, rel)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	n := info.Size()
	if cloneFile(out, in) == nil {
		st.cloned++
	} else {
		n, err = io.Copy(out, io.LimitReader(in, n))
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	st.files++
	st.bytes += n
	return os.Chtimes(dest, info.ModTime(), info.ModTime())
}

// treeSize is the bytes of every regular file in the tree.
func treeSize(tree fs.FS) (int64, error) {
	var total int64
	err := fs.WalkDir(tree, ".", func(_ string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total, err
}

// freeBytes is the space an unprivileged writer may still use under dir.
func freeBytes(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
