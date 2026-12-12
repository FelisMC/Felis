package api

import (
	"testing"
)

func (r *schedRig) outcome(t *testing.T, id int64, result, detail string) *Schedule {
	t.Helper()
	s := r.st.row(t, id)
	if s.RunState != "" || s.LastResult != result || s.LastDetail != detail {
		t.Fatalf("run state %q, result %q %q; want done with %q %q", s.RunState, s.LastResult, s.LastDetail, result, detail)
	}
	return s
}

// step asserts a run waits at step.
func (r *schedRig) step(t *testing.T, id int64, step string) {
	t.Helper()
	if s := r.st.row(t, id); s.RunState != step {
		t.Fatalf("run state %q (result %q %q), want %q", s.RunState, s.LastResult, s.LastDetail, step)
	}
}
