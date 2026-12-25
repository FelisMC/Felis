package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/fileedit"
)

const (
	diskSampleInterval = time.Minute
	diskSampleTimeout  = 7 * time.Minute
	// A long scan is followed by a rest of this many times its length, up to diskSampleMaxRest.
	diskSampleRest    = 4
	diskSampleMaxRest = 6 * time.Minute
	diskSweepInterval = time.Hour
)

type diskUsageCluster interface {
	ListServers(context.Context) ([]api.ServerInfo, error)
	DiskUsageTarget(context.Context, string) (api.DiskUsageTarget, error)
	PublishDiskUsage(context.Context, api.DiskUsageTarget, int64, time.Time) error
	RecordDiskUsageFailure(ctx context.Context, target api.DiskUsageTarget, atLeast int64, failedAt time.Time) error
}

type diskUsageFiles interface {
	DiskUsage(context.Context, string) (fileedit.DiskScan, error)
	Sweep(ctx context.Context, server string, dirs []string) error
}

type fileWorlds interface {
	WithFileWorld(ctx context.Context, server string, write func(context.Context) error) error
}

type diskSampler struct {
	cluster diskUsageCluster
	files   diskUsageFiles
	worlds  fileWorlds
	stderr  io.Writer
	due     map[string]time.Time
	sweepAt map[string]time.Time
}

func newDiskSampler(cluster diskUsageCluster, files diskUsageFiles, worlds fileWorlds, stderr io.Writer) *diskSampler {
	return &diskSampler{cluster: cluster, files: files, worlds: worlds, stderr: stderr, due: map[string]time.Time{}, sweepAt: map[string]time.Time{}}
}

func (d *diskSampler) run(ctx context.Context) {
	ticker := time.NewTicker(diskSampleInterval)
	defer ticker.Stop()
	for {
		if err := d.collect(ctx); err != nil && ctx.Err() == nil {
			fmt.Fprintf(d.stderr, "felis api: disk sampling: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// collect scans every server that is due, stopped ones too, one volume at a time.
func (d *diskSampler) collect(ctx context.Context) error {
	read, cancel := context.WithTimeout(ctx, 10*time.Second)
	servers, err := d.cluster.ListServers(read)
	cancel()
	if err != nil {
		return err
	}
	for _, server := range servers {
		if err := ctx.Err(); err != nil {
			return err
		}
		started := time.Now()
		if started.Before(d.due[server.Name]) {
			continue
		}
		leftovers, err := d.sample(ctx, server.Name)
		// The login space and a server that was just deleted have no files to measure.
		if err != nil && !errors.Is(err, api.ErrNotFound) && ctx.Err() == nil {
			fmt.Fprintf(d.stderr, "felis api: disk sampling for %s: %v\n", server.Name, err)
		}
		d.due[server.Name] = time.Now().Add(min(diskSampleRest*time.Since(started), diskSampleMaxRest))
		if len(leftovers) > 0 {
			d.sweep(ctx, server.Name, leftovers)
		}
	}
	return ctx.Err()
}

func (d *diskSampler) sample(ctx context.Context, server string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, diskSampleTimeout)
	defer cancel()
	target, err := d.cluster.DiskUsageTarget(ctx, server)
	if err != nil {
		return nil, err
	}
	scan, err := d.files.DiskUsage(ctx, server)
	if errors.Is(err, fileedit.ErrScanFailed) {
		return nil, errors.Join(err, d.cluster.RecordDiskUsageFailure(ctx, target, 0, time.Now().UTC()))
	}
	if err != nil {
		return nil, err
	}
	if scan.SweepNow {
		delete(d.sweepAt, server)
	}
	if scan.Partial {
		err := fmt.Errorf("the scan stopped at a limit after counting %d bytes", scan.UsedBytes)
		return scan.Leftovers, errors.Join(err, d.cluster.RecordDiskUsageFailure(ctx, target, scan.UsedBytes, time.Now().UTC()))
	}
	return scan.Leftovers, d.cluster.PublishDiskUsage(ctx, target, scan.UsedBytes, time.Now().UTC())
}

func (d *diskSampler) sweep(ctx context.Context, server string, dirs []string) {
	if time.Now().Before(d.sweepAt[server]) {
		return
	}
	d.sweepAt[server] = time.Now().Add(diskSweepInterval)
	err := d.worlds.WithFileWorld(ctx, server, func(ctx context.Context) error { return d.files.Sweep(ctx, server, dirs) })
	if err != nil && ctx.Err() == nil {
		fmt.Fprintf(d.stderr, "felis api: remove abandoned file operation data of %s: %v\n", server, err)
	}
}
