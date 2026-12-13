package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func getDBBackup(t *testing.T, api *API) (int, dbBackupView) {
	t.Helper()
	w := do(api.ExternalHandler(), "GET", "/api/v1/platform/db-backup", "", nil)
	var v dbBackupView
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatalf("body not JSON: %v (%s)", err, w.Body.String())
		}
	}
	return w.Code, v
}

func TestDBBackupAdminOnly(t *testing.T) {
	repo := newFakeRepo()
	api := newTestAPI(repo, newFakeCluster())
	api.External = staticExternal{p: &Principal{UserID: "u1", Role: "user"}}
	if code, _ := getDBBackup(t, api); code != http.StatusForbidden {
		t.Fatalf("player read = %d, want 403", code)
	}
}
