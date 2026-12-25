//go:build pgint

package pgint

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/retention"
	"felis.lolicon.best/internal/store"
)

func TestAuditExportOutlivesTheStatementTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	u, err := url.Parse(os.Getenv("FELIS_TEST_PG_URL"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("statement_timeout", "300ms")
	u.RawQuery = q.Encode()
	limited, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer limited.Close()

	day := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	request := "export-" + suffix(t)
	mustExec(t, `INSERT INTO audit_logs (actor, source, action, request_id, created_at) VALUES ('pgint', 'external', 'export.test', $1, $2)`,
		request, day.Add(time.Hour))
	hold, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Rollback()
	if _, err := hold.ExecContext(ctx, `LOCK TABLE audit_logs IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, err := retention.ExportAudit(ctx, limited.DB(), day, day.AddDate(0, 0, 1), &out)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the export ended after the statement timeout: %v", err)
	case <-time.After(time.Second):
	}
	if err := hold.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), request) {
		t.Fatalf("the export lacks the audit row %s: %s", request, out.String())
	}
}
