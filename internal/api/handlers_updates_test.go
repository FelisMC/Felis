package api

import (
	"testing"
)

// Platform maintenance handlers require Owner access through the operator host.
// Handler tests use an Owner; boundary tests vary the principal explicitly.
func seedUpdatesAPI(t *testing.T) (*API, *fakeRepo) {
	t.Helper()
	repo := newFakeRepo()
	api := newTestAPI(repo, newFakeCluster())
	api.External = staticExternal{p: &Principal{
		UserID: "owner1", Email: "owner@" + testRoot, Role: "owner", ViaAdminAccess: true,
	}}
	return api, repo
}
