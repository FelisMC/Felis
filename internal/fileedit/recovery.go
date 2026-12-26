package fileedit

import (
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"felis.lolicon.best/internal/safeopen"
)

const recoveryMarker = ".keep"

// stagingMaxAge outlasts every file Job, so an older staging folder belongs to one that died.
const stagingMaxAge = defaultAsyncDeadline + time.Hour

// IsStaging reports whether a folder of this name holds the files of an operation while it runs.
func IsStaging(name string) bool {
	return hasRandomSuffix(name, unzipTempPrefix) || hasRandomSuffix(name, moveTempPrefix)
}

func isPartialFile(name string) bool {
	return hasRandomSuffix(name, editTempPrefix) || hasRandomSuffix(name, zipTempPrefix)
}

func isBeingDeleted(name string) bool {
	return hasRandomSuffix(name, deleteTempPrefix)
}

// IsTemporary reports whether an entry of this name exists only while a file operation runs.
func IsTemporary(name string) bool {
	return IsStaging(name) || isPartialFile(name) || isBeingDeleted(name)
}

const stagingSuffixLen = 12

func hasRandomSuffix(name, prefix string) bool {
	suffix, ok := strings.CutPrefix(name, prefix)
	if !ok || len(suffix) != stagingSuffixLen {
		return false
	}
	_, err := hex.DecodeString(suffix)
	return err == nil
}

// SweepStaging removes what dead operations left in dir, after bringing files only they hold back into view.
func SweepStaging(r *os.Root, dir string) {
	d, err := r.Open(dir)
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	d.Close()
	for _, name := range names {
		if !IsTemporary(name) {
			continue
		}
		if info, err := r.Lstat(path.Join(dir, name)); err == nil && time.Since(info.ModTime()) > stagingMaxAge {
			releaseTemporary(r, dir, name)
		}
	}
}

func sweepFolders(r *os.Root, dirs []string) Result {
	for _, dir := range dirs {
		dir = path.Clean(actualPath(dir))
		if !fs.ValidPath(shownName(dir)) || InternalPath(dir) || noLinks(r, dir).Code != "" {
			continue
		}
		SweepStaging(r, dir)
	}
	return Result{}
}

// releaseTemporary removes a dead operation's entry, after bringing files only it holds back into view, and reports whether its space is free.
func releaseTemporary(r *os.Root, dir, name string) bool {
	tmp := path.Join(dir, name)
	if isBeingDeleted(name) {
		return removeTree(r, tmp) == nil
	}
	if isPartialFile(name) {
		info, err := r.Lstat(tmp)
		return err == nil && info.Mode().IsRegular() && r.Remove(tmp) == nil
	}
	if _, err := r.Lstat(path.Join(tmp, recoveryMarker)); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	staged, old := path.Join(tmp, "new"), path.Join(tmp, "old")
	suffix, moved := strings.CutPrefix(name, moveTempPrefix)
	switch {
	case moved && (hasEntries(r, staged) || hasEntries(r, old)):
		_ = preservePlacement(r, dir, tmp, staged, old, suffix, "move-recovery-", NewGuard(r), Result{})
		return false
	case !moved && hasEntries(r, old):
		_ = preservePlacement(r, dir, tmp, staged, old, strings.TrimPrefix(name, unzipTempPrefix), "file-recovery-", NewGuard(r), Result{})
		return false
	default:
		return r.RemoveAll(tmp) == nil
	}
}

func preservePlacement(r *os.Root, dest, tmp, staged, old, suffix, prefix string, guard Guard, res Result) Result {
	res.Code = CodeRecovery
	if marker, err := r.OpenFile(path.Join(tmp, recoveryMarker), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600); err == nil {
		_ = marker.Close()
	}
	retained := path.Join(dest, ".felis-preserved-"+suffix)
	if err := renameNoReplace(r, tmp, retained); err == nil {
		tmp = retained
		staged, old = path.Join(tmp, "new"), path.Join(tmp, "old")
	}
	res.RecoveryPaths = []string{tmp}
	recovery := path.Join(dest, prefix+suffix)
	if err := r.Mkdir(staged, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		res.Error += "; remaining files are preserved in " + tmp + " for administrator recovery"
		return res
	}
	if err := renameNoReplace(r, staged, recovery); err != nil {
		res.Error += "; remaining files are preserved in " + tmp + " for administrator recovery"
		return res
	}
	if hasEntries(r, old) {
		previous := path.Join(recovery, "previous")
		if err := r.Mkdir(previous, 0700); err == nil {
			_ = safeopen.Walk(r, old, func(at string, de fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if at == old {
					return nil
				}
				rel := strings.TrimPrefix(at, old+"/")
				to := path.Join(previous, rel)
				if de.IsDir() {
					return r.Mkdir(to, 0755)
				}
				info, err := de.Info()
				if err != nil {
					return err
				}
				withheld, redact := guard.RuleNow(r, info)
				pathWithheld, pathRedact := ArchiveRule(path.Join(dest, rel))
				if !info.Mode().IsRegular() || withheld || redact || pathWithheld || pathRedact {
					return nil
				}
				return renameNoReplace(r, at, to)
			})
		}
	}
	pruneEmpty(r, old)
	_ = r.Remove(path.Join(tmp, recoveryMarker))
	_ = r.Remove(tmp)
	res.RecoveryPaths = []string{recovery}
	res.Error += "; remaining source files and ordinary backups are preserved in " + recovery
	if hasEntries(r, tmp) {
		res.RecoveryPaths = append(res.RecoveryPaths, tmp)
		res.Error += "; protected or unmovable backups remain in " + tmp + " for administrator recovery"
	}
	return res
}

func hasEntries(r *os.Root, name string) bool {
	f, err := r.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	defer f.Close()
	entries, err := f.ReadDir(1)
	return len(entries) > 0 || err != nil && !errors.Is(err, io.EOF)
}
