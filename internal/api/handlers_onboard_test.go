package api

import (
	"net/http/httptest"
	"testing"
)

const bindTestUUID = "11111111-1111-1111-1111-111111111111"

// seedBindAPI uses real SessionAuth so minted cookies can authenticate subsequent requests.
func seedBindAPI(t *testing.T) (*API, *fakeRepo) {
	t.Helper()
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	api := newTestAPI(repo, newFakeCluster())
	api.External = SessionAuth{Repo: repo, RootDomain: testRoot, Now: api.now}
	return api, repo
}

// mintBindCode mirrors the internal mint (handleCreateLinkCode).
func mintBindCode(t *testing.T, api *API, repo *fakeRepo, code, uuid, authSource string) {
	t.Helper()
	if err := repo.CreateLinkCode(t.Context(), code, uuid, authSource, api.now().Add(LinkCodeTTL)); err != nil {
		t.Fatalf("mint bind code: %v", err)
	}
}

func sessionCookieValue(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookieName && c.Value != "" {
			return c.Value
		}
	}
	t.Fatalf("no %s cookie set (%s)", sessionCookieName, w.Body.String())
	return ""
}
