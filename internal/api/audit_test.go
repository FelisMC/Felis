package api

import (
	"context"
	"database/sql/driver"
	"testing"
	"time"
)

func TestAuditEntrySurvivesADatabaseOutage(t *testing.T) {
	repo := newFakeRepo()
	repo.failAudit = driver.ErrBadConn
	a := newTestAPI(repo, newFakeCluster())
	acted := time.Unix(1_700_000_000, 0)
	a.Now = func() time.Time { return acted }
	a.writeAudit(context.Background(), AuditEntry{Action: "server.command", ServerName: "oak"})
	a.FlushAudit()

	a.Now = func() time.Time { return acted.Add(time.Hour) }
	repo.failAudit = nil
	a.FlushAudit()
	a.FlushAudit()
	if len(repo.audits) != 1 || repo.audits[0].Action != "server.command" || !repo.audits[0].At.Equal(acted) {
		t.Fatalf("audit after the outage = %+v, want the entry once, with the time of its action", repo.audits)
	}
}
