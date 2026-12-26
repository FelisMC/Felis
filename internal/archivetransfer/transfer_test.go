package archivetransfer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/backup"
)

func worldArchive(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	data := []byte("level data")
	if err := tw.WriteHeader(&tar.Header{Name: "world/level.dat", Mode: 0o644, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestSlowTransfersOutliveTheServerTimeouts(t *testing.T) {
	const limit = 500 * time.Millisecond
	ctx := context.Background()
	root, key := t.TempDir(), strings.Repeat("k", 32)
	srv := httptest.NewUnstartedServer(&Server{Root: root, Key: key})
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = limit, limit
	srv.Start()
	defer srv.Close()
	client := Client{URL: srv.URL, Root: root, Key: key}

	t.Run("download", func(t *testing.T) {
		// More than the socket buffers hold, so the server waits for the reader.
		const size = 64 << 20
		file := filepath.Join(root, "survival-1.tar.gz")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(file, size); err != nil {
			t.Fatal(err)
		}
		rc, err := client.Open(ctx, filepath.Base(file))
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		time.Sleep(2 * limit)
		if n, err := io.Copy(io.Discard, rc); err != nil || n != size {
			t.Fatalf("read %d of %d bytes: %v", n, size, err)
		}
	})

	t.Run("upload", func(t *testing.T) {
		archive := worldArchive(t)
		half := len(archive) / 2
		err := client.Put(ctx, "survival-2.tar.gz", "", func(w io.Writer) error {
			if _, err := w.Write(archive[:half]); err != nil {
				return err
			}
			time.Sleep(2 * limit)
			_, err := w.Write(archive[half:])
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(root, "survival-2.tar.gz")); err != nil || !bytes.Equal(got, archive) {
			t.Fatalf("stored %d bytes, %v; want the %d sent", len(got), err, len(archive))
		}
	})
}

func TestRestoreDownloadsTheRecordedArchive(t *testing.T) {
	recorded := sha256.Sum256([]byte("recorded world"))
	for name, tc := range map[string]struct {
		server, stored string
		want           error
	}{
		"same server":             {"survival", "recorded world", nil},
		"server with a new name":  {"creative", "recorded world", nil},
		"archive changed on disk": {"survival", "recorded w0rld", backup.ErrCorrupt},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			root, key := t.TempDir(), strings.Repeat("k", 32)
			srv := httptest.NewServer(&Server{Root: root, Key: key})
			defer srv.Close()
			ref := filepath.Join(root, "survival-1.tar.gz")
			if err := os.WriteFile(ref, []byte(tc.stored), 0o600); err != nil {
				t.Fatal(err)
			}
			client := Client{URL: srv.URL, Root: root, Key: key}
			sum := hex.EncodeToString(recorded[:])
			_, url, token, err := client.Issue(tc.server, http.MethodGet, ref, sum, time.Hour)
			if err != nil {
				t.Fatalf("Issue: %v", err)
			}

			dest := filepath.Join(t.TempDir(), "world.tar.gz")
			if err := Fetch(ctx, url, token, dest, sum, DefaultLimit); !errors.Is(err, tc.want) {
				t.Fatalf("Fetch = %v, want %v", err, tc.want)
			}
			got, err := os.ReadFile(dest)
			if tc.want != nil {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the damaged download was kept: %q, %v", got, err)
				}
				return
			}
			if err != nil || string(got) != "recorded world" {
				t.Fatalf("download = %q, %v", got, err)
			}
		})
	}
}
