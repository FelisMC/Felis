//go:build pgint

package pgint

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
)

// lostAuditAnswer stores the entry and reports the timeout of a lost answer.
type lostAuditAnswer struct{ *api.PGRepo }

func (r lostAuditAnswer) Audit(ctx context.Context, e api.AuditEntry) error {
	if err := r.PGRepo.Audit(ctx, e); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func TestAuditEntryWithALostAnswerIsStoredOnce(t *testing.T) {
	name := "lost-" + suffix(t)
	owner := newUser(t, "user", "lost-answer")
	seedOwnedServer(t, name, owner.ID, false)
	mustExec(t, `INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, expires_at)
		VALUES ($1, $2, $3, $4, 64, 'manual', 'present', now() + interval '90 days')`,
		"bk-"+name, name, owner.ID, "/archives/"+name+".tar.gz")
	a := &api.API{Repo: lostAuditAnswer{repo}, Cluster: &stubRestoreCluster{}, Internal: stubOpsAuth{}, Restorer: &stubRestorer{}}

	w := httptest.NewRecorder()
	a.InternalHandler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/internal/servers/"+name+"/restore", nil))
	if w.Code != http.StatusAccepted {
		t.Fatalf("restore = %d %s, want 202", w.Code, w.Body.String())
	}
	a.FlushAudit()
	a.FlushAudit()

	var rows int
	if err := db.QueryRow(`SELECT count(*) FROM audit_logs WHERE action = 'backup.restore' AND server_name = $1`, name).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("one restore has %d audit rows, want 1", rows)
	}
}

func TestRepeatedAuditInsertKeepsEveryActionOfARequest(t *testing.T) {
	ctx := context.Background()
	actor := "repeat-" + suffix(t)
	first := api.AuditEntry{
		Actor: actor, ActorUserID: newUser(t, "user", "repeat").ID, Source: "external", Action: "server.batch", ServerName: "oak",
		RequestID: actor, ClientIP: "192.0.2.7", UserAgent: "pgint", Payload: []byte(`{"step": 1}`), At: time.Now(),
	}
	otherTarget, otherDetail := first, first
	otherTarget.ServerName = "birch"
	otherDetail.Payload = []byte(`{"step": 2}`)
	withoutRequest := api.AuditEntry{Actor: actor, Source: "internal:pgint", Action: "server.batch", At: first.At}

	entries := []api.AuditEntry{first, otherTarget, otherDetail, withoutRequest}
	for _, e := range entries {
		for range 2 {
			if err := repo.AuditOnce(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
	}
	var rows int
	if err := db.QueryRow(`SELECT count(*) FROM audit_logs WHERE actor = $1`, actor).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != len(entries) {
		t.Fatalf("%d different actions, each inserted twice, have %d audit rows", len(entries), rows)
	}
}
