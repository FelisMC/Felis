package fileedit

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"felis.lolicon.best/internal/safeopen"
)

const MaxSearchResults = 500
const MaxSearchDepth = 16

func search(r *os.Root, base, query string) Result {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return Result{Code: CodeBadPath, Error: "a filename search needs a query"}
	}
	base = path.Clean(base)
	info, err := r.Stat(base)
	if err != nil {
		return failure(err, base)
	}
	if !info.IsDir() {
		return Result{Code: CodeBadPath, Error: "search starts in a folder"}
	}
	result := Result{Entries: []Entry{}, Avail: -1}
	err = safeopen.Walk(r, base, func(name string, entry fs.DirEntry, err error) error {
		if name != base && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if name == base {
			return nil
		}
		if InternalPath(name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		relative := strings.TrimPrefix(name, base+"/")
		if base == "." {
			relative = name
		}
		if strings.Contains(strings.ToLower(shownName(entry.Name())), query) {
			if len(result.Entries) == MaxSearchResults {
				result.Truncated = true
				return fs.SkipAll
			}
			info, err := entry.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			result.Entries = append(result.Entries, Entry{Name: shownName(relative), Size: info.Size(), IsDir: info.IsDir(), ModTime: info.ModTime()})
		}
		if !entry.IsDir() {
			return nil
		}
		if strings.Count(relative, "/") >= MaxSearchDepth {
			result.Truncated = true
			return fs.SkipDir
		}
		if holdsChunks(r, name) {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return failure(err, base)
	}
	return result
}

// holdsChunks tells a world's chunk folder from another folder of the same name.
func holdsChunks(r *os.Root, dir string) bool {
	switch path.Base(dir) {
	case "region", "entities", "poi":
	default:
		return false
	}
	f, err := r.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	for {
		names, err := f.Readdirnames(256)
		if slices.ContainsFunc(names, isChunkFile) {
			return true
		}
		if err != nil {
			return false
		}
	}
}

func isChunkFile(name string) bool {
	return strings.HasSuffix(name, ".mca") || strings.HasSuffix(name, ".mcr")
}
