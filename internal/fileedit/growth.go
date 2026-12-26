package fileedit

import (
	"context"
	"slices"
	"sync"
	"time"
)

type growth struct {
	at    time.Time
	bytes int64
}

// growthLog keeps what synchronous operations added to each world until a disk scan counts it.
type growthLog struct {
	mu       sync.Mutex
	byServer map[string][]growth
}

func (g *growthLog) add(server string, bytes int64, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.byServer == nil {
		g.byServer = map[string][]growth{}
	}
	g.byServer[server] = append(g.byServer[server], growth{at: at, bytes: bytes})
}

// since sums what was added at or after the scan at sampledAt and forgets the rest.
func (g *growthLog) since(server string, sampledAt time.Time) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	kept := slices.DeleteFunc(g.byServer[server], func(entry growth) bool { return entry.at.Before(sampledAt) })
	if len(kept) == 0 {
		delete(g.byServer, server)
		return 0
	}
	g.byServer[server] = kept
	var total int64
	for _, entry := range kept {
		total += entry.bytes
	}
	return total
}

// StorageSample is what a disk scan says about a server's storage allotment.
type StorageSample struct {
	// Left is negative once the allotment is exceeded and nil when unknown.
	Left *int64
	At   time.Time
	// Staged is how much the scan counted in the temporary files of each running operation, by stagingSuffix.
	Staged map[string]int64
}

// uncounted is what an operation adds to the world beyond the bytes the scan met in its temporary files.
func (s StorageSample) uncounted(op OpState) int64 {
	var added int64
	switch {
	case op.Result != nil:
		added = op.Result.Grew
	case op.State == OpRunning:
		added = max(op.Done, op.Total)
	}
	return added - min(max(added, 0), s.Staged[stagingSuffix(op.ID)])
}

// storageToFill is the storage left at the last disk scan less what file operations added since.
func (e *Editor) storageToFill(ctx context.Context, server string) (*int64, time.Time) {
	sample := e.storageLeft(ctx, server)
	if sample.Left == nil {
		return nil, sample.At
	}
	// Jobs that cannot be listed leave the scan's number in force.
	grown, _ := e.Runner.Grown(ctx, e.Config.withDefaults().Namespace, server, sample)
	return new(*sample.Left - grown - e.grown.since(server, sample.At)), sample.At
}

// Grown sums what a server's background operations add beyond sample, those that run now and those that ended at or after it.
func (k *K8sRunner) Grown(ctx context.Context, namespace, server string, sample StorageSample) (int64, error) {
	jobs, podOf, err := k.asyncJobs(ctx, namespace, server)
	if err != nil {
		return 0, err
	}
	var grown int64
	for i := range jobs {
		job := &jobs[i]
		pod := podOf[job.Labels[LabelOpID]]
		ended := opState(job, pod, "").Finished
		if !growsWorld(job.Labels[LabelMode]) || pod == nil || !ended.IsZero() && ended.Before(sample.At) {
			continue
		}
		log, _ := k.logTail(ctx, namespace, pod.Name)
		grown += sample.uncounted(opState(job, pod, log))
	}
	return grown, nil
}
