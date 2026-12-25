package build

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// Bound extracted bytes and entries before the kubelet enforces emptyDir limits.
const (
	MaxContextBytes   int64 = 4 << 30
	maxContextEntries       = 200_000
	// maxContextHeaders leaves 4 KiB of headers and padding for each entry.
	maxContextHeaders int64 = maxContextEntries * 4 << 10
)

// ErrBadContext marks an archive the build would refuse.
var ErrBadContext = errors.New("unusable build context")

func badContext(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrBadContext}, a...)...)
}

var errContextTooLarge = badContext("it expands past %d bytes", MaxContextBytes)

// boundedReader fails once left bytes are read, so a cut-off archive never looks complete.
type boundedReader struct {
	r    io.Reader
	left int64
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, errContextTooLarge
	}
	n, err := b.r.Read(p[:min(int64(len(p)), b.left)])
	b.left -= int64(n)
	return n, err
}

// WalkContext calls visit for each file and directory of a gzip-compressed tar and refuses absolute paths, parent escapes, links and special files.
func WalkContext(r io.Reader, visit func(name string, hdr *tar.Header, body io.Reader) error) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return badContext("not a valid gzip tarball: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(&boundedReader{r: zr, left: MaxContextBytes + maxContextHeaders})
	left := MaxContextBytes
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if errors.Is(err, errContextTooLarge) {
			return errContextTooLarge
		}
		if err != nil {
			return badContext("read the tarball: %w", err)
		}
		if entries++; entries > maxContextEntries {
			return badContext("more than %d entries", maxContextEntries)
		}
		name := filepath.Clean(hdr.Name)
		if name == "." || hdr.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		// filepath.Clean collapses any "a/../../b", so these two checks are a sufficient zip-slip guard.
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return badContext("entry %q escapes the context directory", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
			return badContext("entry %q has unsupported type %q (links and special files are refused)", hdr.Name, string(hdr.Typeflag))
		}
		if hdr.Size < 0 {
			return badContext("entry %q has a negative size", hdr.Name)
		}
		if left -= hdr.Size; left < 0 {
			return errContextTooLarge
		}
		if err := visit(name, hdr, tr); err != nil {
			return err
		}
	}
}

// CheckContext reads a whole build context and refuses one the build could not use.
func CheckContext(r io.Reader) error {
	hasDockerfile := false
	err := WalkContext(r, func(name string, hdr *tar.Header, _ io.Reader) error {
		hasDockerfile = hasDockerfile || name == "Dockerfile" && hdr.Typeflag == tar.TypeReg
		return nil
	})
	if err != nil {
		return err
	}
	if !hasDockerfile {
		return badContext("no Dockerfile at the top level of the archive")
	}
	return nil
}
