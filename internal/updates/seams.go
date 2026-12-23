package updates

import (
	"context"
	"time"
)

// ReleaseSource is never queried for pinned components.
type ReleaseSource interface {
	Latest(ctx context.Context, comp Component) (Version, error)
}

// RunResult collects per-component failures without aborting the update cycle.
type RunResult struct {
	Plan []Action
	// SourceErrors causes affected components to plan ActionNone.
	SourceErrors map[string]error
}

// Check looks up the newest release of every component that is not pinned and plans what is due.
func Check(ctx context.Context, source ReleaseSource, components []Component, now time.Time) RunResult {
	res := RunResult{SourceErrors: map[string]error{}}
	latest := map[string]Version{}
	for _, c := range components {
		if c.Policy == PolicyPinned {
			continue
		}
		v, err := source.Latest(ctx, c)
		if err != nil {
			res.SourceErrors[c.Name] = err
			continue
		}
		latest[c.Name] = v
	}
	res.Plan = PlanUpdates(components, latest, now)
	return res
}
