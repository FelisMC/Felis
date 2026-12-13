package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"felis.lolicon.best/internal/archivepolicy"
	"felis.lolicon.best/internal/reaper"
)

func archiveAPI() (*API, *fakeRepo) {
	repo := newFakeRepo()
	a := newTestAPI(repo, newFakeCluster())
	host := reaper.DefaultConfig()
	host.ManualCooldown = time.Hour
	a.ArchivePolicy = &ArchivePolicy{Repo: repo, Host: host, HostAudit: 365 * 24 * time.Hour}
	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true}}
	return a, repo
}

const archivePath = "/api/v1/settings/archive-policy"

func readArchivePolicy(t *testing.T, a *API) ArchivePolicyView {
	t.Helper()
	w := do(a.ExternalHandler(), "GET", archivePath, "", nil)
	var v ArchivePolicyView
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("read = %d %s", w.Code, w.Body.String())
	}
	return v
}

func putArchivePolicy(a *API, p archivepolicy.Policy, revision string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(struct {
		archivepolicy.Policy
		Revision string `json:"revision"`
	}{p, revision})
	return do(a.ExternalHandler(), "PUT", archivePath, string(body), jsonHeader)
}

func TestArchivePolicyRoutesAreOwnerOnly(t *testing.T) {
	for _, role := range []string{"user", "admin"} {
		a, repo := archiveAPI()
		a.External = staticExternal{p: &Principal{UserID: "x", Role: role, ViaAdminAccess: role == "admin"}}
		for _, method := range []string{"GET", "PUT", "DELETE"} {
			if w := do(a.ExternalHandler(), method, archivePath, `{}`, jsonHeader); w.Code != http.StatusForbidden {
				t.Errorf("%s %s = %d", role, method, w.Code)
			}
		}
		if len(repo.settings) != 0 {
			t.Fatalf("%s wrote the policy", role)
		}
	}
}

func TestArchivePolicyAsksForAFreshProof(t *testing.T) {
	a, repo := archiveAPI()
	v := readArchivePolicy(t, a)
	p := &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true, ViaSession: true, EmailVerified: true}
	repo.passkeyCreds["owner-key"] = PasskeyCredential{ID: "owner-key", UserID: p.UserID, UserVerified: true}
	a.External = staticExternal{p: p}
	if w := putArchivePolicy(a, v.Policy, v.Revision); w.Code != http.StatusForbidden || decodeErr(t, w) != "reauth_required" {
		t.Errorf("save = %d %s", w.Code, w.Body.String())
	}
	if w := do(a.ExternalHandler(), "DELETE", archivePath, "", nil); w.Code != http.StatusForbidden || decodeErr(t, w) != "reauth_required" {
		t.Errorf("clear = %d %s", w.Code, w.Body.String())
	}
	if len(repo.settings) != 0 {
		t.Fatal("an unproven request wrote the policy")
	}
}
