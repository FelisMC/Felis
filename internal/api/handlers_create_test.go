package api

// newCreateAPI admits the canonical test image and exposes its stores for assertions.
func newCreateAPI() (*API, *fakeRepo, *fakeCluster, *fakeBuilder) {
	repo := newFakeRepo()
	cl := newFakeCluster()
	fb := &fakeBuilder{admitted: map[string]bool{admittedImage: true}}
	api := newTestAPI(repo, cl)
	api.Builder = fb
	api.External = staticExternal{p: &Principal{UserID: "a", Email: "admin@example.net",
		Role: "admin", ViaAdminAccess: true}}
	return api, repo, cl, fb
}

const admittedImage = "registry.felis.svc:5000/mc:1"
