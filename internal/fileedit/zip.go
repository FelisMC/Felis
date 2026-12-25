package fileedit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
)

func packZip(r *os.Root, rootPath string, req Request) Result {
	names, res := selectedPaths(r, req.Paths)
	if res.Code != "" {
		return res
	}
	target := path.Clean(req.To)
	if !fs.ValidPath(shownName(target)) || target == "." || !strings.HasSuffix(strings.ToLower(target), ".zip") || InternalPath(target) {
		return Result{Code: CodeBadPath, Error: "the archive destination must be a zip file inside the server"}
	}
	if res := noLinks(r, path.Dir(target)); res.Code != "" {
		return res
	}
	for _, name := range names {
		if target == name || strings.HasPrefix(target, name+"/") {
			return Result{Code: CodeBadPath, Error: "an archive cannot be created inside its selected source"}
		}
	}
	check := func() Result { return checkZipTarget(r, target, req.Overwrite) }
	if res := check(); res.Code != "" {
		return res
	}
	d, err := OpenSelectedDownload(rootPath, req.Paths)
	if err != nil {
		return Result{Code: CodeBadPath, Error: err.Error()}
	}
	defer d.Close()
	free, bounded := spaceLeft(rootPath, req.StorageLeft)
	var done int64
	result, err := landChecked(r, target, stagingPath(OpZip, target, req.OpID), target, 0o644, func(w io.Writer) error {
		if bounded {
			w = &spaceWriter{w, free}
		}
		out := countingWriter{w, func(n int) {
			done += int64(n)
			if req.Progress != nil {
				req.Progress(done, 0)
			}
		}}
		return d.WriteTo(context.Background(), out)
	}, check)
	if err != nil {
		return Result{Code: CodeBadPath, Error: fmt.Sprintf("pack zip: %v", err)}
	}
	if result.Code == CodeNoSpace {
		result.Avail = free
	}
	if result.Code == "" {
		result.Bytes = done
		if req.Progress != nil {
			req.Progress(done, done)
		}
	}
	return result
}

func checkZipTarget(r *os.Root, target string, overwrite bool) Result {
	info, err := r.Lstat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Result{}
	case err != nil:
		return failure(err, target)
	case !info.Mode().IsRegular():
		return typeConflict(target, "is not a regular file")
	case !overwrite:
		return conflictResult(".", map[string]bool{target: true})
	default:
		return Result{}
	}
}

// spaceWriter reports a full volume once more than left bytes are written.
type spaceWriter struct {
	w    io.Writer
	left int64
}

func (s *spaceWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > s.left {
		return 0, syscall.ENOSPC
	}
	n, err := s.w.Write(p)
	s.left -= int64(n)
	return n, err
}
