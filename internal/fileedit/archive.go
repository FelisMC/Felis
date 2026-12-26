package fileedit

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"strings"
)

type archiveEntry struct {
	name    string
	archive bool
	mode    fs.FileMode
	size    int64
	open    func() (io.ReadCloser, error)
}

type archiveWalk func(func(archiveEntry) Result) Result

// zipEncrypted is the bit of a zip entry's flags that marks its data as password-protected.
const zipEncrypted = 0x1

func zipEntries(files []*zip.File) archiveWalk {
	return func(visit func(archiveEntry) Result) Result {
		for _, f := range files {
			if f.Flags&zipEncrypted != 0 {
				return Result{Code: CodeArchiveEncrypted, Entry: entryName(f.Name), Error: "the archive is protected with a password"}
			}
			if f.UncompressedSize64 > math.MaxInt64 {
				return Result{Code: CodeArchiveInvalid, Entry: entryName(f.Name), Error: "archive entry declares an impossible size"}
			}
			entry := archiveEntry{name: entryName(f.Name), archive: true, mode: f.Mode(), size: int64(f.UncompressedSize64), open: f.Open}
			if strings.HasSuffix(entry.name, "/") {
				entry.mode |= fs.ModeDir
			}
			if f.Method != zip.Store && f.Method != zip.Deflate && !entry.mode.IsDir() {
				return Result{Code: CodeArchiveUnsupported, Entry: entry.name, Error: fmt.Sprintf(
					"%s is packed with zip method %d, which cannot be read; pack it with Deflate or as tar.gz", entry.name, f.Method)}
			}
			if res := visit(entry); res.Code != "" {
				return res
			}
		}
		return Result{}
	}
}

func openArchive(f *os.File, name string, size int64) (archiveWalk, Result) {
	name = strings.ToLower(name)
	if strings.HasSuffix(name, ".zip") {
		reader, err := zip.NewReader(f, size)
		if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
			return nil, Result{Code: CodeArchiveInvalid, Error: err.Error()}
		}
		return zipEntries(reader.File), Result{}
	}
	gzipped := strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")
	if !strings.HasSuffix(name, ".tar") && !gzipped {
		return nil, Result{Code: CodeBadPath, Error: "supported archives are zip, tar, tar.gz and tgz"}
	}
	return func(visit func(archiveEntry) Result) Result {
		return walkTarArchive(f, gzipped, visit)
	}, Result{}
}

func walkTarArchive(f *os.File, gzipped bool, visit func(archiveEntry) Result) Result {
	invalid := func(err error) Result {
		return Result{Code: CodeArchiveInvalid, Error: fmt.Sprintf("cannot read archive: %v", err)}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return invalid(err)
	}
	var source io.Reader = f
	var compressed *gzip.Reader
	if gzipped {
		var err error
		compressed, err = gzip.NewReader(f)
		if err != nil {
			return invalid(err)
		}
		defer compressed.Close()
		source = compressed
	}
	reader := tar.NewReader(source)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			if compressed != nil {
				if _, err := io.Copy(io.Discard, compressed); err != nil {
					return invalid(err)
				}
			}
			return Result{}
		}
		if err != nil {
			return invalid(err)
		}
		// git archive and GitHub put the commit in a global header, which holds no file.
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if header.Typeflag == tar.TypeSymlink || header.Typeflag == tar.TypeLink {
			return Result{Code: CodeArchiveSymlink, Entry: entryName(header.Name), Error: "archives containing links are not extracted"}
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir {
			return Result{Code: CodeArchiveUnsafe, Entry: entryName(header.Name), Error: "archive contains a special file"}
		}
		entry := archiveEntry{
			name:    entryName(header.Name),
			archive: true,
			mode:    header.FileInfo().Mode(),
			size:    header.Size,
			open:    func() (io.ReadCloser, error) { return io.NopCloser(reader), nil },
		}
		if res := visit(entry); res.Code != "" {
			return res
		}
	}
}
