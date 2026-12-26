package main

import (
	"bytes"
	"context"
	"crypto/rand"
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

	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/worldexport"
)

func TestHalfRestoredWorldIsNotArchivedAsANormalBackup(t *testing.T) {
	for _, tc := range []struct {
		mode               worldexport.HalfRestored
		interrupted        bool
		refused, archived  bool
		wantDeclinedUpload bool
	}{
		{mode: worldexport.HalfRestoredRefuse, archived: true},
		{mode: worldexport.HalfRestoredRefuse, interrupted: true, refused: true},
		{mode: worldexport.HalfRestoredSkip, interrupted: true, wantDeclinedUpload: true},
		{mode: worldexport.HalfRestoredKeep, interrupted: true, archived: true},
	} {
		name := string(tc.mode) + " a finished world"
		if tc.interrupted {
			name = string(tc.mode) + " a half-restored world"
		}
		t.Run(name, func(t *testing.T) {
			world, archives := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(world, "level.dat"), []byte("world"), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.interrupted {
				if err := os.WriteFile(filepath.Join(world, backup.IncompleteRestoreMarker), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			key := strings.Repeat("k", 32)
			srv := httptest.NewServer(&archivetransfer.Server{Root: archives, Key: key})
			defer srv.Close()
			client := archivetransfer.Client{URL: srv.URL, Root: archives, Key: key}
			ctx := context.Background()
			ticket, url, token, err := client.Issue("survival", http.MethodPut, "", "", time.Hour)
			if err != nil {
				t.Fatal(err)
			}

			if err := exportArchive(ctx, url, token, world, "survival", tc.mode, io.Discard); (err != nil) != tc.refused {
				t.Fatalf("exportArchive = %v, want refused %v", err, tc.refused)
			}
			if _, err := os.Stat(ticket.Ref); (err == nil) != tc.archived {
				t.Fatalf("archive on the volume: %v, want present %v", err, tc.archived)
			}
			receipt, err := client.Receipt(ctx, ticket.ID)
			if (err != nil) != tc.refused {
				t.Fatalf("Receipt = (%+v, %v)", receipt, err)
			}
			if receipt.Declined != tc.wantDeclinedUpload || (receipt.Size > 0) != tc.archived {
				t.Fatalf("receipt = %+v, want declined %v and an archive %v", receipt, tc.wantDeclinedUpload, tc.archived)
			}
		})
	}
}

func TestArchiveServiceLearnsWhatTheArchiveLeavesOut(t *testing.T) {
	world, archives := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(world, "level.dat"), []byte("world"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{"world_nether", "world_the_end"} {
		if err := os.Symlink("level.dat", filepath.Join(world, link)); err != nil {
			t.Fatal(err)
		}
	}
	key := strings.Repeat("k", 32)
	srv := httptest.NewServer(&archivetransfer.Server{Root: archives, Key: key})
	defer srv.Close()
	client := archivetransfer.Client{URL: srv.URL, Root: archives, Key: key}
	ctx := context.Background()
	ticket, url, token, err := client.Issue("survival", http.MethodPut, "", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := exportArchive(ctx, url, token, world, "survival", worldexport.HalfRestoredRefuse, io.Discard); err != nil {
		t.Fatalf("exportArchive: %v", err)
	}
	if receipt, err := client.Receipt(ctx, ticket.ID); err != nil || receipt.SkippedEntries != 2 {
		t.Fatalf("Receipt = (%+v, %v), want 2 skipped entries", receipt, err)
	}
}

func TestDownloadOfADamagedBackupNamesTheDamage(t *testing.T) {
	ctx := context.Background()
	world, archives := t.TempDir(), t.TempDir()
	content := make([]byte, 64<<10)
	if _, err := rand.Read(content); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(world, "level.dat"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if _, _, err := backup.WriteTarGz(ctx, &archive, world, nil); err != nil {
		t.Fatal(err)
	}
	recorded := sha256.Sum256(archive.Bytes())
	damaged := archive.Bytes()
	damaged[len(damaged)/2] ^= 0xff
	ref := filepath.Join(archives, "survival-1.tar.gz")
	if err := os.WriteFile(ref, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	err := exportBackup(ctx, srv.URL, "token", ref, archives, hex.EncodeToString(recorded[:]), io.Discard)
	if !errors.Is(err, errBackupDigest) {
		t.Fatalf("exportBackup = %v, want %v", err, errBackupDigest)
	}
}
