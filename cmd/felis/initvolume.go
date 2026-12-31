package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"syscall"

	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/safeopen"
)

// Use os.Root/lchown for hostPath ownership; report and skip individual failures.
func cmdInitVolume(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init-volume", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", defaultForwardingDataDir, "world volume mount to hand to the game uid")
	uid := fs.Int64("uid", naming.GameUID, "owner uid for every entry")
	gid := fs.Int64("gid", naming.GameGID, "owner gid for every entry")
	keepOwners := fs.Bool("keep-owners", false, "leave the owner of every entry as it is")
	var folders []string
	fs.Func("folder", "folder to create where nothing exists yet; repeat for each one", func(value string) error { folders = append(folders, value); return nil })
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root, err := os.OpenRoot(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "felis init-volume: open %s: %v\n", *dataDir, err)
		return 1
	}
	defer root.Close()
	if _, err := root.Lstat(backup.IncompleteRestoreMarker); err == nil {
		fmt.Fprintf(stderr, "The last restore into this world stopped before it finished, so the world may be part old and part new. Restore a backup again, or delete %s in the file manager to start the world as it is.\n", backup.IncompleteRestoreMarker)
		return 1
	}
	for _, name := range folders {
		if _, err := root.Stat(name); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := root.MkdirAll(name, 0o755); err != nil {
			fmt.Fprintf(stderr, "felis init-volume: create %s: %v\n", name, err)
			return 1
		}
	}
	own := root.Lchown
	if *keepOwners {
		own = func(string, int, int) error { return nil }
	}
	res, err := chownTree(root, int(*uid), int(*gid), own)
	if err == nil && len(res.staging) > 0 {
		for _, dir := range res.staging {
			fileedit.SweepStaging(root, dir)
		}
		res, err = chownTree(root, int(*uid), int(*gid), own)
	}
	if err != nil {
		fmt.Fprintf(stderr, "felis init-volume: %v\n", err)
		return 1
	}
	for _, f := range res.failures {
		fmt.Fprintf(stderr, "felis init-volume: %s\n", f)
	}
	if *keepOwners {
		fmt.Fprintf(stdout, "felis init-volume: %d entries checked, owners kept\n", res.checked)
		return 0
	}
	fmt.Fprintf(stdout, "felis init-volume: %d entries checked, %d handed to %d:%d, %d failed\n",
		res.checked, res.changed, *uid, *gid, len(res.failures))
	return 0
}

// chownResult caps failures, so a volume of unownable files cannot flood the pod log.
type chownResult struct {
	checked  int
	changed  int
	failures []string
	staging  []string // folders holding temporary entries of a file operation
}

const maxReportedChownFailures = 20

// Root access failure aborts ownership setup; per-entry failures accumulate in the result.
func chownTree(root *os.Root, uid, gid int, chown func(name string, uid, gid int) error) (chownResult, error) {
	var res chownResult
	fail := func(name string, err error) {
		if len(res.failures) < maxReportedChownFailures {
			res.failures = append(res.failures, fmt.Sprintf("%s: %v", name, err))
		} else if len(res.failures) == maxReportedChownFailures {
			res.failures = append(res.failures, "further failures not listed")
		}
	}
	err := safeopen.Walk(root, ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if name == "." {
				return walkErr
			}
			fail(name, walkErr)
			// A directory that cannot be listed is skipped as a whole; a file error has nothing below it to skip.
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		res.checked++
		if dir := path.Dir(name); fileedit.IsTemporary(d.Name()) && !slices.Contains(res.staging, dir) {
			res.staging = append(res.staging, dir)
		}
		info, err := d.Info()
		if err != nil {
			fail(name, err)
			return nil
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) == uid && int(st.Gid) == gid {
			return nil
		}
		if err := chown(name, uid, gid); err != nil {
			if !errors.Is(err, fs.ErrNotExist) { // gone mid-walk: nothing left to own
				fail(name, err)
			}
			return nil
		}
		res.changed++
		return nil
	})
	return res, err
}
