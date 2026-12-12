package api

import (
	"context"

	"felis.lolicon.best/internal/worldexport"
)

type fakeExporter struct {
	reqs []worldexport.Request
	err  error
	// stopped receives Job deletions from the asynchronous sweep.
	stopped chan string
}

func (f *fakeExporter) Stop(_ context.Context, job string) error {
	f.stopped <- job
	return nil
}

func (f *fakeExporter) Start(_ context.Context, r worldexport.Request) (string, error) {
	f.reqs = append(f.reqs, r)
	if f.err != nil {
		return "", f.err
	}
	return worldexport.JobName(r.Server, r.ID), nil
}
