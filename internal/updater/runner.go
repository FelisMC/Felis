package updater

import (
	"context"
	"time"

	"felis.lolicon.best/internal/updates"
)

// VersionGatherer errors omit that component from planning rather than comparing against an invented zero version.
type VersionGatherer interface {
	Current(ctx context.Context, spec Spec) (updates.Version, error)
}

// Runner checks each spec's installed version against its newest release; it changes nothing.
type Runner struct {
	Gatherer VersionGatherer
	Source   updates.ReleaseSource
	Specs    []Spec
}

type Result struct {
	RunResult    updates.RunResult
	GatherErrors map[string]error
}

// Run records gather failures per component.
func (rn *Runner) Run(ctx context.Context) Result {
	res := Result{GatherErrors: map[string]error{}}
	var comps []updates.Component
	for _, spec := range rn.Specs {
		cur, err := rn.Gatherer.Current(ctx, spec)
		if err != nil {
			res.GatherErrors[spec.Name] = err
			continue
		}
		comps = append(comps, updates.Component{Name: spec.Name, Current: cur, Policy: spec.Policy, Manageable: spec.Manageable})
	}

	res.RunResult = updates.Check(ctx, rn.Source, comps, time.Now())
	return res
}
