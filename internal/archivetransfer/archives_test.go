package archivetransfer

import (
	"bytes"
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
)

func TestArchivesByName(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	key := strings.Repeat("k", 32)
	ts := httptest.NewServer(&Server{Root: root, Key: key, Limit: 1 << 20, freeBytes: func() (int64, error) { return 1 << 30, nil }})
	defer ts.Close()
	c := Client{URL: ts.URL, Key: key}
	world := archiveBytes(t)
	sum := sha256.Sum256(world)
	want := hex.EncodeToString(sum[:])
	write := func(b []byte) func(io.Writer) error {
		return func(w io.Writer) error { _, err := w.Write(b); return err }
	}

	if _, err := c.Size(ctx, "alice-1.tar.gz"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("size of an absent archive = %v, want not exist", err)
	}
	if err := c.Put(ctx, "alice-1.tar.gz", strings.Repeat("0", 64), write(world)); err == nil {
		t.Fatal("an archive hashing to another digest was stored")
	}
	if _, err := os.Stat(filepath.Join(root, "alice-1.tar.gz")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused archive is on the volume: %v", err)
	}
	if err := c.Put(ctx, "alice-1.tar.gz", want, write(world)); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx, "alice-1.tar.gz", "", write(archiveBytes(t))); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second put = %v, want exists", err)
	}
	if n, err := c.Size(ctx, "alice-1.tar.gz"); err != nil || n != int64(len(world)) {
		t.Fatalf("size = %d, %v; want %d", n, err, len(world))
	}
	rc, err := c.Open(ctx, "alice-1.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, world) {
		t.Fatal("the archive read back differs from the one stored")
	}
	if err := c.Put(ctx, "bob-1.tar.gz", "", write([]byte("not an archive"))); err == nil {
		t.Fatal("a file that is no tar.gz was stored")
	}

	outside := filepath.Join(filepath.Dir(root), "outside.tar.gz")
	for _, path := range []string{"/archives/..%2Foutside.tar.gz", "/archives/.alice-1.tar.gz.partial", "/archives/alice-1.tar.gz"} {
		for _, auth := range []string{"Bearer " + key, "Bearer " + strings.Repeat("x", 32)} {
			if path == "/archives/alice-1.tar.gz" && auth == "Bearer "+key {
				continue
			}
			req, _ := http.NewRequest(http.MethodPut, ts.URL+path, bytes.NewReader(world))
			req.Header.Set("Authorization", auth)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode < 400 {
				t.Fatalf("PUT %s with %q answered %d", path, auth[:12], resp.StatusCode)
			}
		}
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a put escaped the archive root: %v", err)
	}
}
