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
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/worldexport"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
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

func TestAnUploadedEmptyWorldPushesOutNoOlderBackup(t *testing.T) {
	const ns = "minecraft"
	ctx := context.Background()
	for _, tc := range []struct {
		what         string
		background   string
		file         string
		wantRecorded bool
	}{
		{what: "a manual backup of an empty world"},
		{what: "a scheduled backup of an empty world", background: backupjob.ReasonScheduled},
		{what: "a task's backup of an empty world", background: backupjob.ReasonTask},
		{what: "a failover copy of an empty world", background: backupjob.ReasonReplica, wantRecorded: true},
		{what: "a scheduled backup of a played world", background: backupjob.ReasonScheduled, file: "level.dat", wantRecorded: true},
	} {
		t.Run(tc.what, func(t *testing.T) {
			world, archives := t.TempDir(), t.TempDir()
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(world, tc.file), []byte("world"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			key := strings.Repeat("k", 32)
			srv := httptest.NewServer(&archivetransfer.Server{Root: archives, Key: key})
			defer srv.Close()
			recorded := false
			m := &distributed.Manager{
				Client: fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).Build(), Namespace: ns, Image: "felis:test", Controller: "main",
				Archive: archivetransfer.Client{URL: srv.URL, Root: archives, Key: key},
				Resolve: func(context.Context, string) (placement.World, error) {
					return placement.World{Claim: "world-survival-0", Node: "worker"}, nil
				},
				Record: func(context.Context, distributed.Backup) error { recorded = true; return nil },
			}
			if err := m.CreateBackupJob(ctx, backupjob.JobParams{Server: "survival", JobName: "backup-survival-1", Background: tc.background}); err != nil {
				t.Fatal(err)
			}
			var job batchv1.Job
			if err := m.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "backup-survival-1"}, &job); err != nil {
				t.Fatal(err)
			}
			upload := job.Spec.Template.Spec.Containers[0]
			var token corev1.Secret
			if err := m.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: upload.Env[0].ValueFrom.SecretKeyRef.Name}, &token); err != nil {
				t.Fatal(err)
			}
			t.Setenv(worldexport.TokenEnv, string(token.Data[worldexport.TokenSecretKey]))
			var stdout, stderr bytes.Buffer
			if exit := cmdExport(append(upload.Args, "--worlds-root", world), &stdout, &stderr); exit != 0 {
				t.Fatalf("felis export = %d, stdout %q, stderr %q", exit, &stdout, &stderr)
			}
			job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
			if err := m.Client.Status().Update(ctx, &job); err != nil {
				t.Fatal(err)
			}
			if err := m.SettleBackups(ctx); err != nil {
				t.Fatalf("SettleBackups: %v", err)
			}
			if recorded != tc.wantRecorded {
				t.Fatalf("recorded = %v, want %v", recorded, tc.wantRecorded)
			}
			if err := m.Client.Get(ctx, client.ObjectKeyFromObject(&job), &job); err != nil {
				t.Fatal(err)
			}
			if _, holdsTheWorld := job.Labels[maintenance.LabelArchivePending]; holdsTheWorld {
				t.Fatal("the finished upload still holds the world")
			}
		})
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
