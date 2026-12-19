package api

import (
	"context"
	"testing"
	"time"

	"felis.lolicon.best/internal/distributed"
)

// An automatic failover restores the last backup, so starting it before the configured delay discards play the lost node may still hold.
func TestAutomaticFailoverWaitsTheFullDelayAfterTheAPISeesTheNodeLost(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	for _, tc := range []struct {
		name  string
		since time.Time
	}{
		{"node condition dated hours back by a clock step", start.Add(-3 * time.Hour)},
		{"node deleted from the cluster", time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeRepo()
			repo.byName["survival"] = &ServerRecord{Name: "survival", Subdomain: "survival", OwnerID: "u-owner"}
			repo.backups = []fakeBackup{{view: BackupView{ID: "b1", ServerName: "survival", FormerOwner: "u-owner", Status: "present", CreatedAt: start.Add(-time.Hour)}, ref: "ref-b1"}}
			repo.settings[failoverPolicyKey] = []byte(`{"automatic":true,"afterMinutes":10,"replicaMinutes":0}`)
			dist := &fakeDistribution{
				lost: map[string]time.Time{"w1": tc.since}, controllerUp: true, failTarget: "b",
				placed: map[string][]distributed.PlacedServer{"w1": {{Name: "survival", DesiredState: "Running"}}},
			}
			now := start
			a := newTestAPI(repo, newFakeCluster())
			a.Distribution = dist
			a.Now = func() time.Time { return now }

			for _, after := range []time.Duration{0, 9 * time.Minute} {
				now = start.Add(after)
				if err := a.FailoverTick(context.Background()); err != nil {
					t.Fatalf("tick %v after the loss was seen: %v", after, err)
				}
				if len(dist.begun) != 0 {
					t.Fatalf("failover started %v after the loss was seen, before the 10-minute delay: %+v", after, dist.begun)
				}
			}
			now = start.Add(10 * time.Minute)
			if err := a.FailoverTick(context.Background()); err != nil {
				t.Fatalf("tick at the delay: %v", err)
			}
			if len(dist.begun) != 1 || dist.begun[0].server != "survival" || dist.begun[0].target != "b" || dist.begun[0].backup.Ref != "ref-b1" {
				t.Fatalf("failover after the delay = %+v, want survival restored on b from ref-b1", dist.begun)
			}
		})
	}
}
