package api

import (
	"context"
	"errors"
	"fmt"

	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
)

type fakeDistribution struct {
	calls         int
	target, owner string

	// Failover fixtures override nodes, accepted targets, lost-node errors, placements and recorded operations.
	nodes        []distributed.Node
	targets      map[string]bool
	lostErr      error
	placed       map[string][]distributed.PlacedServer
	begun        []fakeFailover
	beginErr     map[string]error
	pending      []string
	lost         map[string]distributed.Loss
	controllerUp bool
	failTarget   string
	replicas     []distributed.ReplicaCandidate
	needed       string
}

type fakeFailover struct {
	server, target, owner string
	backup                archivetransfer.Receipt
}

func (d *fakeDistribution) Nodes(context.Context) ([]distributed.Node, error) {
	d.calls++
	if d.nodes != nil {
		return d.nodes, nil
	}
	return []distributed.Node{{Name: "b", Ready: true, Approved: true, Addresses: []string{}}}, nil
}

func (d *fakeDistribution) ValidateNode(_ context.Context, name string) error {
	if name != "b" && !d.targets[name] {
		return fmt.Errorf("%w: node %q is not approved", placement.ErrNotAdmitted, name)
	}
	return nil
}

func (d *fakeDistribution) BeginMigration(_ context.Context, name, target, owner string) (distributed.Operation, error) {
	d.calls++
	d.target = target
	d.owner = owner
	return distributed.Operation{ID: "op", Server: name, State: "backing_up"}, nil
}

func (d *fakeDistribution) Migration(context.Context, string, string) (distributed.Operation, error) {
	d.calls++
	return distributed.Operation{ID: "op", State: "failed"}, nil
}

func (d *fakeDistribution) RetryMigration(context.Context, string, string) (distributed.Operation, error) {
	d.calls++
	return distributed.Operation{ID: "op", State: "restoring"}, nil
}

func (d *fakeDistribution) AbortMigration(context.Context, string, string) (distributed.Operation, error) {
	d.calls++
	return distributed.Operation{ID: "op", State: "aborted"}, nil
}

func (d *fakeDistribution) LostNode(_ context.Context, name string) (*corev1.Node, error) {
	if d.lostErr != nil {
		return nil, d.lostErr
	}
	return &corev1.Node{}, nil
}

func (d *fakeDistribution) ServersOn(_ context.Context, node string) ([]distributed.PlacedServer, error) {
	return d.placed[node], nil
}

func (d *fakeDistribution) BeginFailover(_ context.Context, server, target, owner string, backup archivetransfer.Receipt) (distributed.Operation, error) {
	if err := d.beginErr[server]; err != nil {
		return distributed.Operation{}, err
	}
	d.begun = append(d.begun, fakeFailover{server, target, owner, backup})
	return distributed.Operation{ID: "fo-" + server, Kind: distributed.KindFailover, Server: server, TargetNode: target, State: "fencing"}, nil
}

func (d *fakeDistribution) KeepStopped(context.Context, string) error { return nil }

func (d *fakeDistribution) FencePending(context.Context) ([]string, error) { return d.pending, nil }

func (d *fakeDistribution) FailoverTarget(context.Context) (string, error) {
	if d.failTarget == "" {
		return "", errors.New("no online node can take the worlds")
	}
	return d.failTarget, nil
}

func (d *fakeDistribution) LostNodes(context.Context) (map[string]distributed.Loss, bool, error) {
	return d.lost, d.controllerUp, nil
}

func (d *fakeDistribution) NeedsArchive(_ context.Context, ref string) (bool, error) {
	return ref == d.needed, nil
}

func (d *fakeDistribution) ReplicaCandidates(context.Context) ([]distributed.ReplicaCandidate, error) {
	return d.replicas, nil
}
