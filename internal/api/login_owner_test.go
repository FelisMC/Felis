package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
)

func TestLoginSpaceChangesAreOwnerOnly(t *testing.T) {
	a, _, cl, ext := seedCollaboratorFixture(t, "Stopped", false)
	cl.byName[naming.SystemLoginServer] = &ServerInfo{
		Name:         naming.SystemLoginServer,
		Subdomain:    naming.SystemLoginServer,
		Phase:        "Stopped",
		DesiredState: string(v1alpha1.DesiredStopped),
		Memory:       "1Gi",
		StorageSize:  "2Gi",
	}
	files := a.Files.(*fakeFileEditor)
	h := a.ExternalHandler()

	content := []byte(`{}`)
	sum := sha256.Sum256(content)
	write := `{"content":"` + base64.StdEncoding.EncodeToString(content) + `","content_sha256":"` + hex.EncodeToString(sum[:]) + `"}`
	base := "/api/v1/servers/" + naming.SystemLoginServer
	changes := []struct{ method, path, body string }{
		{"PUT", base + "/file?path=plugins/auth/config.yml", write},
		{"POST", base + "/files/mkdir?path=plugins/extra", ""},
		{"POST", base + "/restore-backup", `{}`},
		{"PATCH", base, `{"java_flags":["-Xss1m"]}`},
	}

	ext.set(&Principal{UserID: "u-admin", Username: "admin", Role: "admin", ViaAdminAccess: true, ViaSession: true, EmailVerified: true}, nil)
	for _, c := range changes {
		if w := do(h, c.method, c.path, c.body, jsonHeader); w.Code != http.StatusForbidden || decodeErr(t, w) != "login_owner_only" {
			t.Errorf("admin %s %s = %d %s, want 403 login_owner_only", c.method, c.path, w.Code, w.Body)
		}
	}
	if files.calls != 0 {
		t.Fatalf("refused changes reached the file editor %d times", files.calls)
	}
	if w := do(h, "GET", base+"/files?path=plugins", "", nil); w.Code != http.StatusOK {
		t.Errorf("admin listing = %d %s, want 200", w.Code, w.Body)
	}
	if w := do(h, "PUT", base+"/file?path="+naming.ExperienceConfigFile, write, jsonHeader); w.Code != http.StatusOK {
		t.Errorf("admin experience settings save = %d %s, want 200", w.Code, w.Body)
	}

	ext.set(&Principal{UserID: "u-owner", Username: "owner", Email: "owner@example.net", Role: "owner", ViaAdminAccess: true, ViaSession: true, EmailVerified: true}, nil)
	if w := do(h, "POST", base+"/files/mkdir?path=plugins/extra", "", nil); w.Code != http.StatusOK {
		t.Errorf("owner mkdir = %d %s, want 200", w.Code, w.Body)
	}
	if w := do(h, "PATCH", base, `{"java_flags":["-Xss1m"]}`, jsonHeader); w.Code != http.StatusOK {
		t.Errorf("owner startup change = %d %s, want 200", w.Code, w.Body)
	}
}
