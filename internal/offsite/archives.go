package offsite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Archives holds world archives by file name.
type Archives interface {
	// Size fails with os.ErrNotExist when name is absent.
	Size(ctx context.Context, name string) (int64, error)
	Open(ctx context.Context, name string) (io.ReadCloser, error)
	// Put stores what fill writes as name, failing when a non-empty want is not its SHA-256.
	Put(ctx context.Context, name, want string, fill func(io.Writer) error) error
}

// DirArchives is an archive volume mounted at a directory.
type DirArchives string

func (d DirArchives) Size(_ context.Context, name string) (int64, error) {
	fi, err := os.Stat(filepath.Join(string(d), name))
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func (d DirArchives) Open(_ context.Context, name string) (io.ReadCloser, error) {
	return os.Open(filepath.Join(string(d), name))
}

func (d DirArchives) Put(_ context.Context, name, want string, fill func(io.Writer) error) error {
	dst := filepath.Join(string(d), name)
	if err := writeVerified(dst, 0o644, want, fill); err != nil {
		return err
	}
	alignOwner(dst, string(d))
	return nil
}

// hashesTo reads the stored archive and reports whether want is its SHA-256.
func hashesTo(ctx context.Context, a Archives, name, want string) bool {
	rc, err := a.Open(ctx, name)
	if err != nil {
		return false
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == strings.ToLower(strings.TrimSpace(want))
}

// writeVerified writes dst through a temporary file, which it removes when fill fails or the content does not hash to a non-empty want.
func writeVerified(dst string, mode os.FileMode, want string, fill func(io.Writer) error) error {
	tmp := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".partial")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = f.Chmod(mode)
	h := sha256.New()
	var out io.Writer = f
	if want != "" {
		out = io.MultiWriter(f, h)
	}
	if err == nil {
		err = fill(out)
	}
	if err == nil && want != "" {
		if got := hex.EncodeToString(h.Sum(nil)); got != strings.ToLower(strings.TrimSpace(want)) {
			err = damaged("offsite: %s hashes to %s, catalog records %s", filepath.Base(dst), got, want)
		}
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
