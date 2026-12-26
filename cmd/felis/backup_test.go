package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/backupjob"
)

// A recorded backup replaces an older one, so the copy of a running server is recorded only when it is known to be intact.
func TestCopyOfARunningServerIsNotRecordedUnconfirmed(t *testing.T) {
	for name, tc := range map[string]struct {
		confirmedAfter, droppedAfter time.Duration
		want                         error
	}{
		"confirmed late":    {5 * time.Minute, time.Hour, nil},
		"never confirmed":   {2 * time.Hour, time.Hour, errCopyUnconfirmed},
		"dropped meanwhile": {2 * time.Hour, 2 * time.Minute, context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tc.droppedAfter)
				defer cancel()
				start := time.Now()
				err := awaitConfirmation(ctx, func() (bool, error) {
					age := time.Since(start)
					if age < time.Minute {
						return false, errors.New("database down")
					}
					return age >= tc.confirmedAfter, nil
				})
				if !errors.Is(err, tc.want) {
					t.Fatalf("awaitConfirmation = %v, want %v", err, tc.want)
				}
			})
		})
	}
}

func TestHalfRestoredWorldIsNotBackedUpOnTheNode(t *testing.T) {
	for _, tc := range []struct {
		reason         string
		exit           int
		stdout, stderr string
	}{
		{reason: reasonManual, exit: 1, stderr: backup.IncompleteRestoreMarker},
		{reason: backupjob.ReasonScheduled, exit: 1, stderr: backup.IncompleteRestoreMarker},
		{reason: backupjob.ReasonReplica, exit: 1, stderr: backup.IncompleteRestoreMarker},
		{reason: backupjob.ReasonMigration, exit: 1, stderr: backup.IncompleteRestoreMarker},
		{reason: backupjob.ReasonPreRestore, stdout: "no safety snapshot is taken"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			world, archives := t.TempDir(), t.TempDir()
			for _, name := range []string{"level.dat", backup.IncompleteRestoreMarker} {
				if err := os.WriteFile(filepath.Join(world, name), []byte("world"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cfg := filepath.Join(t.TempDir(), "felis.toml")
			toml := fmt.Sprintf("[database]\nurl = \"postgres://felis@127.0.0.1:1/felis\"\n[archive]\nstore = \"tarLocal\"\nlocal_path = %q\n", archives)
			if err := os.WriteFile(cfg, []byte(toml), 0o600); err != nil {
				t.Fatal(err)
			}

			var stdout, stderr bytes.Buffer
			exit := cmdBackup([]string{"--config", cfg, "--server", "survival", "--worlds-root", world, "--reason", tc.reason}, &stdout, &stderr)
			if exit != tc.exit || !strings.Contains(stdout.String(), tc.stdout) || !strings.Contains(stderr.String(), tc.stderr) {
				t.Fatalf("cmdBackup = %d, stdout %q, stderr %q; want exit %d naming %q", exit, &stdout, &stderr, tc.exit, tc.stdout+tc.stderr)
			}
			left, err := os.ReadDir(archives)
			if err != nil {
				t.Fatal(err)
			}
			if len(left) != 0 {
				t.Fatalf("the archive store holds %v after a refused backup, want nothing", left)
			}
		})
	}
}
