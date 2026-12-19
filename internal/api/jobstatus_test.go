package api

import (
	"context"
)

type fakeJobStatus struct {
	jobs []AsyncJob
	err  error
	got  string
}

func (f *fakeJobStatus) LatestJobs(_ context.Context, server string) ([]AsyncJob, error) {
	f.got = server
	return f.jobs, f.err
}

func (f *fakeJobStatus) RestoreJobs(context.Context) ([]AsyncJob, error) {
	return f.jobs, f.err
}
