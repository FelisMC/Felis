//go:build pgint

package pgint

import (
	"context"
	"slices"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/reaper"
)

func TestAProtectedServerWithoutAnOwnerIsStillBackedUp(t *testing.T) {
	sfx := suffix(t)
	kept, free := "kept-"+sfx, "free-"+sfx
	now := mustNow()
	for name, protected := range map[string]bool{kept: true, free: false} {
		mustExec(t, `INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb, protected, created_at, last_active_at)
			VALUES ($1, 100, 128, 1, $2, $3, $4)`, name, protected, now.Add(-48*time.Hour), now.Add(-time.Hour))
	}
	due, err := repo.ScheduledBackupCandidates(context.Background(), now, false)
	if err != nil {
		t.Fatal(err)
	}
	listed := func(name string) bool {
		return slices.ContainsFunc(due, func(c api.ScheduledCandidate) bool { return c.Name == name })
	}
	if !listed(kept) || listed(free) {
		t.Fatalf("servers due a backup = %+v; want the protected %s and not the free %s", due, kept, free)
	}
}

func TestExcessBackupsPerOwner(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	u := newUser(t, "user", "keep")
	prev := newUser(t, "user", "keep-prev")
	sfx := suffix(t)
	name := "keep-" + sfx
	if _, err := db.ExecContext(ctx,
		`INSERT INTO servers (name, owner_id, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, $2, 100, 128, 1)`,
		name, u.ID); err != nil {
		t.Fatalf("seed server: %v", err)
	}
	now := time.Now().UTC()
	var ids []string
	for i, owner := range []string{prev.ID, prev.ID, prev.ID, u.ID, u.ID} {
		id := "bk-keep-" + sfx + "-" + string(rune('0'+i))
		ids = append(ids, id)
		created := now.Add(time.Duration(i-5) * time.Hour)
		if _, err := db.ExecContext(ctx,
			`INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at)
			 VALUES ($1, $2, $3, $4, 1, 'scheduled', 'present', $5, $6)`,
			id, name, owner, "/archives/"+id+".tar.gz", created, created.Add(90*reaper.Day)); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	excess, err := st.ExcessBackups(ctx, name, u.ID, "scheduled", 1, "")
	if err != nil {
		t.Fatalf("ExcessBackups: %v", err)
	}
	if len(excess) != 1 || excess[0].ID != ids[3] {
		t.Fatalf("excess for the owner = %+v; want only %s", excess, ids[3])
	}
	excess, err = st.ExcessBackups(ctx, name, prev.ID, "scheduled", 1, "")
	if err != nil {
		t.Fatalf("ExcessBackups(previous owner): %v", err)
	}
	if len(excess) != 2 || excess[0].ID != ids[0] || excess[1].ID != ids[1] {
		t.Fatalf("excess for the previous owner = %+v; want %s, %s", excess, ids[0], ids[1])
	}
}
