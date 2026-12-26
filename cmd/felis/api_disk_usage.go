package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/fileedit"
)

const (
	diskSampleInterval = time.Minute
	diskSampleTimeout  = 7 * time.Minute
	// A long scan is followed by a rest of this many times its length, or of one length once files changed, up to diskSampleMaxRest.
	diskSampleRest    = 4
	diskSampleMaxRest = 6 * time.Minute
	diskSweepInterval = time.Hour
)

type diskUsageCluster interface {
	ListServers(context.Context) ([]api.ServerInfo, error)
	DiskUsageTarget(context.Context, string) (api.DiskUsageTarget, error)
	PublishDiskUsage(ctx context.Context, target api.DiskUsageTarget, scan fileedit.DiskScan, sampledAt time.Time) error
	RecordDiskUsageFailure(ctx context.Context, target api.DiskUsageTarget, scan fileedit.DiskScan, failedAt time.Time) error
}

type diskUsageFiles interface {
	DiskUsage(context.Context, string) (fileedit.DiskScan, error)
	Sweep(ctx context.Context, server string, dirs, deletions []string) error
}

type fileWorlds interface {
	WithFileWorld(ctx context.Context, server string, write func(context.Context) error) error
	FileChanges(ctx context.Context) (map[string]time.Time, error)
}

type diskSampler struct {
	cluster diskUsageCluster
	files   diskUsageFiles
	worlds  fileWorlds
	stderr  io.Writer
	// began is when the last scan began, in whole seconds like the end of a Job.
	began   map[string]time.Time
	ended   map[string]time.Time
	sweepAt map[string]time.Time
	// swept are the ended deletions that a sweep has gone through, so one that is still there waits for the next hourly sweep.
	swept map[string][]string
}

func newDiskSampler(cluster diskUsageCluster, files diskUsageFiles, worlds fileWorlds, stderr io.Writer) *diskSampler {
	return &diskSampler{cluster: cluster, files: files, worlds: worlds, stderr: stderr,
		began: map[string]time.Time{}, ended: map[string]time.Time{}, sweepAt: map[string]time.Time{}, swept: map[string][]string{}}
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
	defer cancel()
	servers, err := d.cluster.ListServers(read)
	if err != nil {
		return err
	}
	changes, err := d.worlds.FileChanges(read)
	if err != nil {
		fmt.Fprintf(d.stderr, "felis api: disk sampling: read when files last changed: %v\n", err)
	}
	for _, server := range servers {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().Before(d.due(server.Name, changes[server.Name])) {
			continue
		}
		d.began[server.Name] = time.Now().UTC().Truncate(time.Second)
		scan, err := d.sample(ctx, server.Name)
		// The login space and a server that was just deleted have no files to measure.
		if err != nil && !errors.Is(err, api.ErrNotFound) && ctx.Err() == nil {
			fmt.Fprintf(d.stderr, "felis api: disk sampling for %s: %v\n", server.Name, err)
		}
		d.ended[server.Name] = time.Now()
		if len(scan.Leftovers)+len(scan.Deletions) > 0 {
			d.sweep(ctx, server.Name, scan)
		}
	}
	return ctx.Err()
}

// due returns when a server's next scan may begin if its files last changed at changed.
func (d *diskSampler) due(server string, changed time.Time) time.Time {
	began, ended := d.began[server], d.ended[server]
	rest := ended.Sub(began)
	if changed.Before(began) {
		rest *= diskSampleRest
	}
	return ended.Add(min(rest, diskSampleMaxRest))
}

func (d *diskSampler) sample(ctx context.Context, server string) (fileedit.DiskScan, error) {
	ctx, cancel := context.WithTimeout(ctx, diskSampleTimeout)
	defer cancel()
	target, err := d.cluster.DiskUsageTarget(ctx, server)
	if err != nil {
		return fileedit.DiskScan{}, err
	}
	scan, err := d.files.DiskUsage(ctx, server)
	if errors.Is(err, fileedit.ErrScanFailed) {
		return scan, errors.Join(err, d.cluster.RecordDiskUsageFailure(ctx, target, scan, time.Now().UTC()))
	}
	if err != nil {
		return scan, err
	}
	if scan.SweepNow {
		delete(d.sweepAt, server)
	}
	if scan.Closed > 0 {
		fmt.Fprintf(d.stderr, "felis api: disk sampling for %s: %d entries closed to the game user were not counted\n", server, scan.Closed)
	}
	if scan.Partial {
		err := fmt.Errorf("the scan stopped at a limit after counting %d bytes", scan.UsedBytes)
		return scan, errors.Join(err, d.cluster.RecordDiskUsageFailure(ctx, target, scan, time.Now().UTC()))
	}
	// The count may miss a change made during the scan, so the sample is then dated to the scan's beginning.
	sampledAt := time.Now().UTC().Truncate(time.Second)
	if changes, err := d.worlds.FileChanges(ctx); err != nil || !changes[server].Before(d.began[server]) {
		sampledAt = d.began[server]
	}
	return scan, d.cluster.PublishDiskUsage(ctx, target, scan, sampledAt)
}

func (d *diskSampler) sweep(ctx context.Context, server string, scan fileedit.DiskScan) {
	unswept := slices.ContainsFunc(scan.Deletions, func(name string) bool { return !slices.Contains(d.swept[server], name) })
	if !unswept && time.Now().Before(d.sweepAt[server]) {
		return
	}
	d.sweepAt[server] = time.Now().Add(diskSweepInterval)
	err := d.worlds.WithFileWorld(ctx, server, func(ctx context.Context) error {
		return d.files.Sweep(ctx, server, scan.Leftovers, scan.Deletions)
	})
	if err == nil {
		d.swept[server] = scan.Deletions
	} else if ctx.Err() == nil {
		fmt.Fprintf(d.stderr, "felis api: remove abandoned file operation data of %s: %v\n", server, err)
	}
}
