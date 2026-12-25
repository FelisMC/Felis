package main

import (
	"context"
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

			if err := exportArchive(ctx, url, token, world, "survival", tc.mode); (err != nil) != tc.refused {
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
