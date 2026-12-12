package api

import (
	"context"

	"felis.lolicon.best/internal/build"
)

type fakeBuilder struct {
	submitted   *build.Request
	submitErr   error
	getBuilds   map[string]*build.Build
	getErr      error
	getManyIDs  [][]string // one entry per GetMany call
	syncErr     error
	cancelErr   error
	addedRef    string
	addedBy     string
	addErr      error
	removedRef  string
	removeErr   error
	images      []build.Image
	listErr     error
	lastBuildID string
	admitted    map[string]bool
	admitErr    error
	builds      []build.Build
	buildsTotal int
	buildsErr   error
	listOpts    build.ListOpts
	scans       map[string]*build.Scan
	scanErr     error
}

func (f *fakeBuilder) Submit(_ context.Context, req build.Request) (*build.Build, error) {
	if f.submitErr != nil {
		return nil, f.submitErr
	}
	cp := req
	f.submitted = &cp
	return &build.Build{ID: "bld-1", ImageRef: req.ImageRef, Status: build.StatusBuilding,
		RequestedBy: req.RequestedBy}, nil
}

func (f *fakeBuilder) GetMany(_ context.Context, ids []string) (map[string]build.Build, error) {
	f.getManyIDs = append(f.getManyIDs, ids)
	if f.getErr != nil {
		return nil, f.getErr
	}
	out := map[string]build.Build{}
	for _, id := range ids {
		if b, ok := f.getBuilds[id]; ok {
			out[id] = *b
		}
	}
	return out, nil
}

func (f *fakeBuilder) Sync(_ context.Context, id string) (*build.Build, error) {
	f.lastBuildID = id
	if f.syncErr != nil {
		return nil, f.syncErr
	}
	return &build.Build{ID: id, ImageRef: "registry.felis.svc:5000/x:1", Status: build.StatusSucceeded}, nil
}

func (f *fakeBuilder) Cancel(_ context.Context, id string) (*build.Build, error) {
	f.lastBuildID = id
	if f.cancelErr != nil {
		return nil, f.cancelErr
	}
	return &build.Build{ID: id, ImageRef: "registry.felis.svc:5000/x:1", Status: build.StatusCancelled}, nil
}

func (f *fakeBuilder) ListBuilds(_ context.Context, opts build.ListOpts) ([]build.Build, int, error) {
	f.listOpts = opts
	return f.builds, f.buildsTotal, f.buildsErr
}

func (f *fakeBuilder) ListImages(context.Context) ([]build.Image, error) {
	return f.images, f.listErr
}

func (f *fakeBuilder) AddExternalImage(_ context.Context, ref, addedBy string) (*build.Image, error) {
	if f.addErr != nil {
		return nil, f.addErr
	}
	f.addedRef, f.addedBy = ref, addedBy
	return &build.Image{ImageRef: ref, Source: build.SourceExternal, AddedBy: addedBy, Enabled: true}, nil
}

func (f *fakeBuilder) RemoveImage(_ context.Context, ref string) error {
	if f.removeErr != nil {
		return f.removeErr
	}
	f.removedRef = ref
	return nil
}

func (f *fakeBuilder) ImageAdmitted(_ context.Context, ref string) (bool, error) {
	if f.admitErr != nil {
		return false, f.admitErr
	}
	return f.admitted[ref], nil
}

func (f *fakeBuilder) Scan(_ context.Context, id string) (*build.Scan, error) {
	if f.scanErr != nil {
		return nil, f.scanErr
	}
	if s, ok := f.scans[id]; ok {
		return s, nil
	}
	return nil, build.ErrNotFound
}
