//go:build pgint

package pgint

import (
	"context"
	"testing"
	"time"

	"felis.lolicon.best/internal/reaper"
)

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
