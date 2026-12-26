package main

import (
	"context"
	"errors"
	"fmt"

	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// diskAwareRunner names a full node disk as the reason why a file Job did not run.
type diskAwareRunner struct {
	fileedit.Runner
	nodes   client.Reader
	resolve placement.Resolver
}

func (d diskAwareRunner) Run(ctx context.Context, p fileedit.JobParams) ([]byte, error) {
	payload, err := d.Runner.Run(ctx, p)
	if !errors.Is(err, fileedit.ErrNoRoom) {
		return payload, err
	}
	if placement.DiskFull(ctx, d.nodes, p.NodeName) {
		return nil, fmt.Errorf("%w: %w", placement.ErrDiskFull, err)
	}
	return payload, err
}

func (d diskAwareRunner) Ops(ctx context.Context, namespace, server string) ([]fileedit.OpState, error) {
	ops, err := d.Runner.Ops(ctx, namespace, server)
	for i := range ops {
		if ops[i].Reason == corev1.PodReasonUnschedulable && d.worldDiskFull(ctx, server) {
			ops[i].Reason = string(corev1.NodeDiskPressure)
		}
	}
	return ops, err
}

func (d diskAwareRunner) worldDiskFull(ctx context.Context, server string) bool {
	world, err := d.resolve(ctx, server)
	return err == nil && placement.DiskFull(ctx, d.nodes, world.Node)
}
