package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestParseBackupHMAndNextDailyTime(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"*-*-* 04:15:00", "04:15"},
		{"03:30", "03:30"},
		{"23:59", "23:59"},
		{"24:00", ""},
		{"weekly", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := parseBackupHM(tc.in); got != tc.want {
			t.Errorf("parseBackupHM(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	now := time.Date(2026, 12, 1, 3, 29, 0, 0, time.UTC)
	if got := nextDailyTime(now, "03:30", defaultDBBackupTime); !got.Equal(time.Date(2026, 12, 1, 3, 30, 0, 0, time.UTC)) {
		t.Fatalf("nextDailyTime before target = %v", got)
	}
	if got := nextDailyTime(now.Add(time.Minute), "03:30", defaultDBBackupTime); !got.Equal(time.Date(2026, 12, 2, 3, 30, 0, 0, time.UTC)) {
		t.Fatalf("nextDailyTime at target = %v", got)
	}
}

func TestHostSchedulerTickTriggerAndHALeader(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "host-settings.env")
	if err := os.WriteFile(settingsPath, []byte("FELIS_DB_BACKUP_TIME='*-*-* 04:15:00'\nFELIS_DB_BACKUP_KEEP='21'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "felis.host.toml")
	cfgTOML := `
[server]
root_domain = "example.com"
[database]
url = "postgres://felis:pass@127.0.0.1:15432/felis"
[offsite]
endpoint = "https://s3.example.com"
bucket = "felis-offsite"
`
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	cur := time.Date(2026, 12, 1, 4, 14, 0, 0, time.UTC)
	leader := true
	var mu sync.Mutex
	var calls []string
	var buf bytes.Buffer

	sched := newHostScheduler(schedulerConfig{
		binary:       "/usr/local/bin/felis",
		configFile:   cfgPath,
		settingsFile: settingsPath,
		dbBackupDir:  filepath.Join(dir, "db"),
		backupPVC:    "felis-backups",
		out:          &buf,
		now:          func() time.Time { return cur },
		isLeader:     func(context.Context, bool) bool { return leader },
		run: func(_ context.Context, name string, args []string) error {
			mu.Lock()
			calls = append(calls, name+":"+args[0])
			mu.Unlock()
			return nil
		},
	})

	statuses := sched.Statuses()
	if len(statuses) != 3 {
		t.Fatalf("Statuses() = %d, want 3 (db-backup, offsite, update-check)", len(statuses))
	}

	// Advance past 04:15: db-backup should fire once.
	cur = time.Date(2026, 12, 1, 4, 15, 0, 0, time.UTC)
	sched.tick(context.Background())
	sched.Wait()

	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()
	if !slices.Equal(got, []string{"db-backup:db"}) {
		t.Fatalf("calls after 04:15 tick = %v, want [db-backup:db]", got)
	}

	// Standby controller skips scheduled ticks.
	leader = false
	cur = time.Date(2026, 12, 1, 5, 30, 0, 0, time.UTC)
	sched.tick(context.Background())
	sched.Wait()

	mu.Lock()
	got = append([]string(nil), calls...)
	mu.Unlock()
	if !slices.Equal(got, []string{"db-backup:db"}) {
		t.Fatalf("standby controller should skip scheduled runs, got %v", got)
	}

	// On-demand Trigger("offsite") runs immediately even if leader flag is false.
	if !sched.Trigger(jobOffsite) {
		t.Fatal("Trigger(offsite) returned false")
	}
	sched.Wait()
	mu.Lock()
	got = append([]string(nil), calls...)
	mu.Unlock()
	if !slices.Equal(got, []string{"db-backup:db", "offsite:offsite"}) {
		t.Fatalf("calls after Trigger(offsite) = %v", got)
	}
}
