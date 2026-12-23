package main

import "testing"

func TestRebuildStartsOverOnlyWhenNothingIsLeftToResume(t *testing.T) {
	interrupted := &restoreState{Bundle: "a.tar", Done: map[string]bool{stepFetchDB: true, stepDatabase: true}}
	finished := &restoreState{Bundle: "a.tar", Done: map[string]bool{stepFetchDB: true, stepDatabase: true, stepRestoreWorlds: true}}
	for _, tc := range []struct {
		name string
		st   *restoreState
		o    restoreOptions
		want bool
	}{
		{"a forced rebuild after a finished one", finished, restoreOptions{force: true}, true},
		{"a forced rebuild from another bundle", interrupted, restoreOptions{force: true, bundle: "b.tar"}, true},
		{"a retry of an interrupted forced rebuild", interrupted, restoreOptions{force: true}, false},
		{"a retry that names the same bundle", interrupted, restoreOptions{force: true, bundle: "a.tar"}, false},
		{"another bundle without force", interrupted, restoreOptions{bundle: "b.tar"}, false},
		{"taking the bucket over after a rehearsal", finished, restoreOptions{takeOver: true}, false},
	} {
		if got := tc.st.startsOver(tc.o); got != tc.want {
			t.Errorf("%s: startsOver = %v, want %v", tc.name, got, tc.want)
		}
	}
}
