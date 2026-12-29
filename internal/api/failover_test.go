package api

import (
	"context"
	"testing"
	"time"

	"felis.lolicon.best/internal/distributed"
)

func TestAutomaticFailoverWaitsTheFullDelayAfterTheAPISeesTheNodeLost(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	for _, tc := range []struct {
		name string
		lost map[string]distributed.Loss
	}{
		{"node condition dated hours back by a clock step", map[string]distributed.Loss{"w1": {Since: start.Add(-3 * time.Hour)}}},
		{"node deleted from the cluster", map[string]distributed.Loss{"w1": {Removed: true}}},
		{"node deleted while two others are offline", map[string]distributed.Loss{
			"w1": {Removed: true}, "w2": {Since: start.Add(-3 * time.Hour)}, "w3": {Since: start.Add(-3 * time.Hour)},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeRepo()
			repo.byName["survival"] = &ServerRecord{Name: "survival", Subdomain: "survival", OwnerID: "u-owner"}
			repo.backups = []fakeBackup{{view: BackupView{ID: "b1", ServerName: "survival", FormerOwner: "u-owner", Status: "present", CreatedAt: start.Add(-time.Hour)}, ref: "ref-b1"}}
			repo.settings[failoverPolicyKey] = []byte(`{"automatic":true,"afterMinutes":10,"replicaMinutes":0}`)
			dist := &fakeDistribution{
				lost: tc.lost, controllerUp: true, failTarget: "b",
				placed: map[string][]distributed.PlacedServer{
					"w1": {{Name: "survival", DesiredState: "Running"}},
					"w2": {{Name: "lobby2", DesiredState: "Running"}},
				},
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

func TestAutomaticFailoverLeavesNodesThatWentOfflineTogether(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	for _, tc := range []struct {
		name  string
		other distributed.Loss
		moved bool
	}{
		{"another node lost seconds later", distributed.Loss{Since: start.Add(-30 * time.Second)}, false},
		{"another node lost and already failed over", distributed.Loss{Since: start.Add(-20 * time.Minute), Fenced: true}, false},
		{"another node lost at an unknown time", distributed.Loss{}, false},
		{"another node broken for weeks", distributed.Loss{Since: start.Add(-21 * 24 * time.Hour)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeRepo()
			repo.byName["survival"] = &ServerRecord{Name: "survival", Subdomain: "survival", OwnerID: "u-owner"}
			repo.backups = []fakeBackup{{view: BackupView{ID: "b1", ServerName: "survival", FormerOwner: "u-owner", Status: "present", CreatedAt: start.Add(-time.Hour)}, ref: "ref-b1"}}
			repo.settings[failoverPolicyKey] = []byte(`{"automatic":true,"afterMinutes":10,"replicaMinutes":0}`)
			dist := &fakeDistribution{
				lost:         map[string]distributed.Loss{"w1": {Since: start.Add(-time.Minute)}, "w2": tc.other},
				controllerUp: true, failTarget: "b",
				placed: map[string][]distributed.PlacedServer{"w1": {{Name: "survival", DesiredState: "Running"}}},
			}
			now := start
			a := newTestAPI(repo, newFakeCluster())
			a.Distribution = dist
			a.Now = func() time.Time { return now }

			for _, after := range []time.Duration{0, 10 * time.Minute} {
				now = start.Add(after)
				if err := a.FailoverTick(context.Background()); err != nil {
					t.Fatalf("tick %v after the loss was seen: %v", after, err)
				}
			}
			if moved := len(dist.begun) > 0; moved != tc.moved {
				t.Fatalf("failovers of w1 = %+v, want started %v", dist.begun, tc.moved)
			}
		})
	}
}

func TestAServerBeingRemovedStaysOnTheLostNode(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	repo := newFakeRepo()
	repo.byName["survival"] = &ServerRecord{Name: "survival", Subdomain: "survival", OwnerID: "u-owner", Retire: &RetireState{RequestedAt: start}}
	repo.backups = []fakeBackup{{view: BackupView{ID: "b1", ServerName: "survival", FormerOwner: "u-owner", Status: "present", CreatedAt: start.Add(-time.Hour)}, ref: "ref-b1"}}
	repo.settings[failoverPolicyKey] = []byte(`{"automatic":true,"afterMinutes":10,"replicaMinutes":0}`)
	dist := &fakeDistribution{
		lost: map[string]distributed.Loss{"w1": {Since: start}}, controllerUp: true, failTarget: "b",
		placed: map[string][]distributed.PlacedServer{"w1": {{Name: "survival", DesiredState: "Stopped"}}},
	}
	now := start
	a := newTestAPI(repo, newFakeCluster())
	a.Distribution = dist
	a.Now = func() time.Time { return now }
	for _, after := range []time.Duration{0, 10 * time.Minute} {
		now = start.Add(after)
		if err := a.FailoverTick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(dist.begun) != 0 {
		t.Fatalf("an automatic failover replaced the world still to be archived: %+v", dist.begun)
	}

	res, err := a.failOver(context.Background(), "w1", "b", AuditEntry{Actor: "u-owner"}, dist.placed["w1"])
	if err != nil {
		t.Fatal(err)
	}
	if len(dist.begun) != 0 || len(res.Skipped) != 1 || res.Skipped[0].Reason != "retiring" {
		t.Fatalf("manual failover = %+v, begun %+v; want the server skipped as retiring", res, dist.begun)
	}
}

type fakeReplicaBackuper struct {
	fakeBackuper
	owners []string
}

func (b *fakeReplicaBackuper) BackupInBackground(_ context.Context, _, owner, _ string) error {
	b.owners = append(b.owners, owner)
	return nil
}

func TestStoppedWorldGetsOneReplicaForItsNewOwner(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	repo := newFakeRepo()
	repo.byName["survival"] = &ServerRecord{Name: "survival", Subdomain: "survival", OwnerID: "u-new"}
	repo.backups = []fakeBackup{{view: BackupView{ID: "b1", ServerName: "survival", FormerOwner: "u-old", Status: "present", CreatedAt: now.Add(-24 * time.Hour)}, ref: "ref-b1"}}
	repo.settings[failoverPolicyKey] = []byte(`{"automatic":false,"afterMinutes":10,"replicaMinutes":60}`)
	cl := newFakeCluster()
	cl.byName["survival"] = &ServerInfo{Name: "survival"}
	backuper := &fakeReplicaBackuper{}
	a := newTestAPI(repo, cl)
	a.Distribution = &fakeDistribution{replicas: []distributed.ReplicaCandidate{{Name: "survival"}}}
	a.Backuper = backuper
	a.Now = func() time.Time { return now }

	if err := a.FailoverTick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(backuper.owners) != 1 || backuper.owners[0] != "u-new" {
		t.Fatalf("replicas started for owners %v, want one for u-new", backuper.owners)
	}

	repo.backups = append(repo.backups, fakeBackup{view: BackupView{ID: "b2", ServerName: "survival", FormerOwner: "u-new", Status: "present", CreatedAt: now}, ref: "ref-b2"})
	now = now.Add(2 * time.Hour)
	if err := a.FailoverTick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(backuper.owners) != 1 {
		t.Fatalf("replicas started for owners %v, want no second copy of an unchanged world", backuper.owners)
	}

	repo.worldChanged = map[string]time.Time{"survival": now.Add(-time.Hour)}
	if err := a.FailoverTick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(backuper.owners) != 2 {
		t.Fatalf("replicas started for owners %v, want a second copy once the world changed", backuper.owners)
	}
}
