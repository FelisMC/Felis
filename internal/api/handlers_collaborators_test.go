package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func seedCollaboratorFixture(t *testing.T, phase string, protected bool) (*API, *fakeRepo, *fakeCluster, *switchExternal) {
	t.Helper()
	repo := newFakeRepo()
	repo.byName["survival"] = &ServerRecord{
		Name:      "survival",
		Subdomain: "survival",
		OwnerID:   "u-srv-owner",
		Protected: protected,
	}
	repo.owners["survival"] = ServerOwnership{
		OwnerID:   "u-srv-owner",
		Owner:     "srv-owner@example.net",
		Protected: protected,
	}
	repo.backups = []fakeBackup{
		{
			view: BackupView{
				ID:          "bk1",
				ServerName:  "survival",
				FormerOwner: "u-srv-owner",
				Status:      "present",
				SizeBytes:   1024,
				CreatedAt:   time.Unix(1_700_000_000, 0),
			},
			ref: "/archives/survival-bk1.tar.gz",
		},
	}

	users := []struct {
		id, name, email, role string
	}{
		{"u-owner", "owner", "owner@example.net", "owner"},
		{"u-admin", "admin", "admin@example.net", "admin"},
		{"u-srv-owner", "srvowner", "srv-owner@example.net", "user"},
		{"u-op", "opuser", "op@example.net", "user"},
		{"u-mgr", "mgruser", "mgr@example.net", "user"},
		{"u-stranger", "stranger", "stranger@example.net", "user"},
	}
	for _, u := range users {
		uv := UserView{ID: u.id, Username: u.name, Email: u.email, Role: u.role, EmailVerified: true}
		repo.seededUsers = append(repo.seededUsers, seededUser{view: uv, detail: UserDetail{UserView: uv}})
		repo.staff[u.name] = &StaffUser{ID: u.id, Username: u.name, Email: u.email, Role: u.role, EmailVerified: true}
	}

	desired := string(v1alpha1.DesiredStopped)
	ready := false
	if phase == "Running" {
		desired = string(v1alpha1.DesiredRunning)
		ready = true
	}
	cl := newFakeCluster()
	cl.byName["survival"] = &ServerInfo{
		Name:            "survival",
		Subdomain:       "survival",
		Phase:           phase,
		Ready:           ready,
		DesiredState:    desired,
		AutostartPolicy: "ownerOnly",
		Memory:          "4Gi",
		StorageSize:     "20Gi",
	}
	cl.list = []ServerInfo{*cl.byName["survival"]}

	ext := &switchExternal{
		p: &Principal{UserID: "u-owner", Username: "owner", Email: "owner@example.net", Role: "owner", ViaAdminAccess: true},
	}
	a := newTestAPI(repo, cl)
	a.External = ext
	a.Files = &fakeFileEditor{paperGlobal: fileedit.PaperGlobalConfig{Values: map[string]any{}, SHA256: testSum}}
	a.FileStage = &fileedit.Stage{Dir: t.TempDir(), MinFree: 1e-9}
	a.InternalBaseURL = "http://felis-api-internal.felis.svc.cluster.local:8081"
	a.Console = &fakeConsole{reply: "ok"}
	a.Backuper = &fakeBackuper{}
	a.Restorer = &fakeRestorer{}
	a.Exporter = &fakeExporter{stopped: make(chan string, 16)}
	a.Schedules = newFakeSchedules()
	a.JobStatus = &fakeJobStatus{}
	a.Distribution = &fakeDistribution{}
	return a, repo, cl, ext
}

func TestServerProtectionRequiresOwner(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Stopped", false)
	h := a.ExternalHandler()

	ext.set(&Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true, ViaSession: true, EmailVerified: true}, nil)
	w := do(h, "PUT", "/api/v1/servers/survival/protection", `{"protected":true}`, jsonHeader)
	if w.Code != http.StatusForbidden {
		t.Fatalf("admin protection toggle: %d %s", w.Code, w.Body.String())
	}

	ext.set(&Principal{UserID: "u-owner", Email: "owner@example.net", Role: "owner", ViaAdminAccess: true, ViaSession: true, EmailVerified: true}, nil)
	w = do(h, "PUT", "/api/v1/servers/survival/protection", `{"protected":true}`, jsonHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("owner enable protection: %d %s", w.Code, w.Body.String())
	}
	if !repo.byName["survival"].Protected {
		t.Fatal("server protection was not persisted")
	}
}

func TestProtectedServerIsolatesUnauthorizedAdminButNotItsOwner(t *testing.T) {
	a, _, _, ext := seedCollaboratorFixture(t, "Stopped", true)
	h := a.ExternalHandler()

	// Unauthorized Admin receives readonly view on status and fleet.
	ext.set(&Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true}, nil)
	w := do(h, "GET", "/api/v1/servers/survival/status", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("admin status on protected server: %d %s", w.Code, w.Body.String())
	}
	var st ServerInfo
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || !st.Protected || st.AccessRole != AccessRoleReadonly {
		t.Fatalf("admin protected status = %+v (err=%v), want protected+readonly", st, err)
	}

	w = do(h, "GET", "/api/v1/fleet", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("fleet: %d %s", w.Code, w.Body.String())
	}
	var fl struct {
		Servers []fleetServerView `json:"servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &fl); err != nil || len(fl.Servers) != 1 ||
		!fl.Servers[0].Protected || fl.Servers[0].AccessRole != AccessRoleReadonly || fl.Servers[0].Claimable {
		t.Fatalf("fleet view = %+v (err=%v)", fl.Servers, err)
	}

	// Unauthorized Admin cannot manage backups listing or mutating routes on protected server.
	w = do(h, "GET", "/api/v1/backups?server=survival", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list backups: %d", w.Code)
	}
	var bks struct {
		Backups []BackupView `json:"backups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &bks); err != nil || len(bks.Backups) != 0 {
		t.Fatalf("protected server backup leaked to unauthorized admin: %+v", bks.Backups)
	}

	for _, tc := range []struct {
		method, path, body string
		hdr                map[string]string
	}{
		{"POST", "/api/v1/servers/survival/wake", "", nil},
		{"POST", "/api/v1/servers/survival/stop", "", nil},
		{"DELETE", "/api/v1/servers/survival/stop", "", nil},
		{"POST", "/api/v1/servers/survival/restart", "", nil},
		{"DELETE", "/api/v1/servers/survival/restart", "", nil},
		{"POST", "/api/v1/servers/survival/kill", "", nil},
		{"POST", "/api/v1/servers/survival/command", `{"command":"list"}`, jsonHeader},
		{"GET", "/api/v1/servers/survival/console", "", nil},
		{"GET", "/api/v1/servers/survival/console/history", "", nil},
		{"GET", "/api/v1/servers/survival/usage", "", nil},
		{"GET", "/api/v1/servers/survival/jobs", "", nil},
		{"GET", "/api/v1/servers/survival/files", "", nil},
		{"PATCH", "/api/v1/servers/survival", `{"displayName":"X"}`, jsonHeader},
		{"GET", "/api/v1/servers/survival/startup-settings", "", nil},
		{"PUT", "/api/v1/servers/survival/tags", `{"tags":["vip"]}`, jsonHeader},
		{"POST", "/api/v1/servers/survival/backup", "", nil},
		{"POST", "/api/v1/servers/survival/restore-backup", `{"backup_id":"bk1"}`, jsonHeader},
		{"DELETE", "/api/v1/backups/bk1", "", nil},
		{"POST", "/api/v1/servers/survival/migrations", `{"targetNode":"b"}`, jsonHeader},
		{"GET", "/api/v1/servers/survival/collaborators", "", nil},
		{"PUT", "/api/v1/servers/survival/collaborators/u-admin", `{"role":"manager"}`, jsonHeader},
		{"DELETE", "/api/v1/servers/survival/collaborators/u-op", "", nil},
	} {
		w := do(h, tc.method, tc.path, tc.body, tc.hdr)
		if w.Code != http.StatusForbidden {
			t.Errorf("unauthorized admin %s %s: status=%d body=%s, want 403", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// The server's owner keeps operating it, but cannot give it up or lift the protection.
	ext.set(&Principal{UserID: "u-srv-owner", Role: "user"}, nil)
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"PATCH", "/api/v1/me/servers/survival", `{"displayName":"Renamed"}`, http.StatusOK},
		{"POST", "/api/v1/servers/survival/wake", "", http.StatusAccepted},
		{"PUT", "/api/v1/servers/survival/retirement", `{"confirm":"survival"}`, http.StatusConflict},
		{"PUT", "/api/v1/servers/survival/protection", `{"protected":false}`, http.StatusForbidden},
		{"PUT", "/api/v1/servers/survival/collaborators/u-op", `{"role":"manager"}`, http.StatusForbidden},
	} {
		w := do(h, tc.method, tc.path, tc.body, jsonHeader)
		if w.Code != tc.want {
			t.Errorf("owner of the protected server %s %s: %d %s, want %d", tc.method, tc.path, w.Code, w.Body.String(), tc.want)
		}
	}
}

func TestCollaboratorManagementAndRoleBoundaries(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Stopped", false)
	h := a.ExternalHandler()

	// On an unprotected server, Admin manages collaborators without escalating onto platform owner.
	ext.set(&Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true}, nil)
	w := do(h, "GET", "/api/v1/servers/survival/collaborators", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("admin list collaborators on unprotected: %d %s", w.Code, w.Body.String())
	}
	w = do(h, "PUT", "/api/v1/servers/survival/collaborators/u-owner", `{"role":"manager"}`, jsonHeader)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("assigning platform owner as collaborator: %d %s", w.Code, w.Body.String())
	}
	w = do(h, "PUT", "/api/v1/servers/survival/collaborators/u-op", `{"role":"operator"}`, jsonHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("add operator collaborator: %d %s", w.Code, w.Body.String())
	}
	w = do(h, "PUT", "/api/v1/servers/survival/collaborators/u-mgr", `{"role":"manager"}`, jsonHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("add manager collaborator: %d %s", w.Code, w.Body.String())
	}

	// Owner enables protected mode; unauthorized Admin is locked out while collaborators retain their server roles.
	ext.set(&Principal{UserID: "u-owner", Role: "owner", ViaAdminAccess: true}, nil)
	if w := do(h, "PUT", "/api/v1/servers/survival/protection", `{"protected":true}`, jsonHeader); w.Code != http.StatusOK {
		t.Fatalf("protect: %d %s", w.Code, w.Body.String())
	}

	// Verify operator permissions (allowed operate endpoints, refused manage/destructive endpoints).
	ext.set(&Principal{UserID: "u-op", Email: "op@example.net", Role: "user"}, nil)
	for _, tc := range []struct {
		method, path, body string
		hdr                map[string]string
		want               int
	}{
		{"GET", "/api/v1/servers/survival/status", "", nil, http.StatusOK},
		{"POST", "/api/v1/servers/survival/wake", "", nil, http.StatusAccepted},
		{"POST", "/api/v1/servers/survival/stop", "", nil, http.StatusAccepted},
		{"DELETE", "/api/v1/servers/survival/stop", "", nil, http.StatusAccepted},
		{"POST", "/api/v1/servers/survival/restart", "", nil, http.StatusAccepted},
		{"DELETE", "/api/v1/servers/survival/restart", "", nil, http.StatusAccepted},
		{"POST", "/api/v1/servers/survival/kill", "", nil, http.StatusForbidden},
		{"GET", "/api/v1/servers/survival/console/history", "", nil, http.StatusOK},
		{"GET", "/api/v1/servers/survival/usage", "", nil, http.StatusOK},
		{"GET", "/api/v1/servers/survival/jobs", "", nil, http.StatusOK},
		{"GET", "/api/v1/servers/survival/allowlist", "", nil, http.StatusOK},
		{"GET", "/api/v1/backups?server=survival", "", nil, http.StatusOK},
		{"POST", "/api/v1/servers/survival/backup", "", nil, http.StatusAccepted},
		{"GET", "/api/v1/servers/survival/files", "", nil, http.StatusForbidden},
		{"GET", "/api/v1/servers/survival/schedules", "", nil, http.StatusForbidden},
		{"PUT", "/api/v1/servers/survival/tags", `{"tags":["x"]}`, jsonHeader, http.StatusForbidden},
		{"GET", "/api/v1/servers/survival/startup-settings", "", nil, http.StatusForbidden},
		{"PATCH", "/api/v1/me/servers/survival", `{"displayName":"Op"}`, jsonHeader, http.StatusForbidden},
		{"POST", "/api/v1/servers/survival/restore-backup", `{"backup_id":"bk1"}`, jsonHeader, http.StatusForbidden},
		{"POST", "/api/v1/servers/survival/world/export", "", nil, http.StatusForbidden},
		{"DELETE", "/api/v1/servers/survival/exports", "", nil, http.StatusForbidden},
		{"POST", "/api/v1/servers/survival/backups/bk1/export", "", nil, http.StatusForbidden},
		{"DELETE", "/api/v1/backups/bk1", "", nil, http.StatusNotFound},
		{"PUT", "/api/v1/servers/survival/retirement", `{"confirm":"survival"}`, jsonHeader, http.StatusForbidden},
	} {
		w := do(h, tc.method, tc.path, tc.body, tc.hdr)
		if w.Code != tc.want {
			t.Errorf("operator %s %s: status=%d body=%s, want %d", tc.method, tc.path, w.Code, w.Body.String(), tc.want)
		}
	}

	// Verify manager collaborator gets manage routes while staying excluded from retirement and admin routes.
	ext.set(&Principal{UserID: "u-mgr", Email: "mgr@example.net", Role: "user"}, nil)
	for _, tc := range []struct {
		method, path, body string
		hdr                map[string]string
		want               int
	}{
		{"GET", "/api/v1/servers/survival/files", "", nil, http.StatusOK},
		{"GET", "/api/v1/servers/survival/schedules", "", nil, http.StatusOK},
		{"PUT", "/api/v1/servers/survival/tags", `{"tags":["vip"]}`, jsonHeader, http.StatusOK},
		{"GET", "/api/v1/servers/survival/startup-settings", "", nil, http.StatusOK},
		{"PATCH", "/api/v1/me/servers/survival", `{"displayName":"Managed"}`, jsonHeader, http.StatusOK},
		{"POST", "/api/v1/servers/survival/restore-backup", `{"backup_id":"bk1"}`, jsonHeader, http.StatusAccepted},
		{"POST", "/api/v1/servers/survival/world/export", "", nil, http.StatusAccepted},
		{"DELETE", "/api/v1/backups/bk1", "", nil, http.StatusOK},
		{"PUT", "/api/v1/servers/survival/retirement", `{"confirm":"survival"}`, jsonHeader, http.StatusForbidden},
		{"PUT", "/api/v1/servers/survival/retirement", `{"confirm":"survival","delete":true}`, jsonHeader, http.StatusForbidden},
		{"PUT", "/api/v1/servers/survival/protection", `{"protected":false}`, jsonHeader, http.StatusForbidden},
		{"GET", "/api/v1/servers/survival/collaborators", "", nil, http.StatusForbidden},
	} {
		w := do(h, tc.method, tc.path, tc.body, tc.hdr)
		if w.Code != tc.want {
			t.Errorf("manager %s %s: status=%d body=%s, want %d", tc.method, tc.path, w.Code, w.Body.String(), tc.want)
		}
	}

	// Previous owner backup cannot be deleted by manager collaborator once ownership belongs to u-srv-owner.
	repo.backups = append(repo.backups, fakeBackup{
		view: BackupView{ID: "bk-prev", ServerName: "survival", FormerOwner: "u-prev", Status: "present", SizeBytes: 512},
		ref:  "/archives/prev.tar.gz",
	})
	w = do(h, "DELETE", "/api/v1/backups/bk-prev", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("manager deleting previous owner archive: %d %s, want 404", w.Code, w.Body.String())
	}

	// In team mode, removing collaborator access revokes panel access immediately.
	a.DefaultMode = ModeTeam
	if w := do(h, "GET", "/api/v1/me", "", nil); w.Code != http.StatusOK {
		t.Fatalf("collaborator /me in team mode: %d %s", w.Code, w.Body.String())
	}
	ext.set(&Principal{UserID: "u-owner", Role: "owner", ViaAdminAccess: true}, nil)
	if w := do(h, "DELETE", "/api/v1/servers/survival/collaborators/u-mgr", "", nil); w.Code != http.StatusNoContent {
		t.Fatalf("remove collaborator: %d %s", w.Code, w.Body.String())
	}
	ext.set(&Principal{UserID: "u-mgr", Email: "mgr@example.net", Role: "user"}, nil)
	w = do(h, "GET", "/api/v1/me", "", nil)
	if w.Code != http.StatusForbidden || decodeErr(t, w) != "team_mode_staff_only" {
		t.Fatalf("removed collaborator /me in team mode: %d %s", w.Code, w.Body.String())
	}
}

func TestStalePageCannotRestoreARemovedCollaborator(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Stopped", false)
	h := a.ExternalHandler()
	const path = "/api/v1/servers/survival/collaborators/u-op"
	if w := do(h, "PUT", path, `{"role":"operator"}`, jsonHeader); w.Code != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "DELETE", path, "", nil); w.Code != http.StatusNoContent {
		t.Fatalf("remove collaborator: %d %s", w.Code, w.Body.String())
	}

	ext.set(&Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true}, nil)
	w := do(h, "PUT", path, `{"role":"manager","expected_role":"operator"}`, jsonHeader)
	if w.Code != http.StatusConflict || decodeErr(t, w) != "collaborator_changed" {
		t.Fatalf("role change on a stale page: %d %s, want 409 collaborator_changed", w.Code, w.Body.String())
	}
	if role, err := repo.UserCollaboratorRole(context.Background(), "survival", "u-op"); err != nil || role != "" {
		t.Fatalf("role of the removed collaborator = %q, %v; want none", role, err)
	}
}

func TestStreamRevokedWhenProtectedOrCollaboratorRemoved(t *testing.T) {
	for _, tc := range []struct {
		name      string
		protected bool
		setup     func(*fakeRepo) *Principal
		revoke    func(*fakeRepo)
	}{
		{
			name:      "admin disconnected when server becomes protected",
			protected: false,
			setup: func(_ *fakeRepo) *Principal {
				return &Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true}
			},
			revoke: func(repo *fakeRepo) {
				_, _ = repo.SetServerProtected(context.Background(), "survival", true, "u-owner")
			},
		},
		{
			name:      "collaborator disconnected when removed",
			protected: true,
			setup: func(repo *fakeRepo) *Principal {
				_, _ = repo.UpsertServerCollaborator(context.Background(), "survival", "u-srv-owner", "u-op", CollabRoleOperator, "u-owner")
				return &Principal{UserID: "u-op", Role: "user"}
			},
			revoke: func(repo *fakeRepo) {
				_ = repo.DeleteServerCollaborator(context.Background(), "survival", "u-op")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shrinkStreamTimers(t, 20*time.Millisecond, time.Hour)
			a, repo, _, ext := seedCollaboratorFixture(t, "Running", tc.protected)
			ext.set(tc.setup(repo), nil)
			started := make(chan struct{})
			a.Logs = &fakeLogStreamer{srcFromCtx: func(ctx context.Context) io.ReadCloser {
				return &ctxBlockingReadCloser{ctx: ctx, first: []byte("boot\n"), firstRead: started, closed: make(chan struct{})}
			}}

			done := make(chan *httptest.ResponseRecorder)
			go func() { done <- do(a.ExternalHandler(), "GET", "/api/v1/servers/survival/console", "", nil) }()
			<-started
			tc.revoke(repo)

			select {
			case w := <-done:
				if !strings.HasSuffix(w.Body.String(), sseRevoked) {
					t.Fatalf("stream ended with %q, want %q", w.Body.String(), sseRevoked)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("stream did not close after access revocation")
			}
		})
	}
}

func TestRemovedManagerLosesOpenTransfers(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Stopped", false)
	if _, err := repo.UpsertServerCollaborator(context.Background(), "survival", "u-srv-owner", "u-mgr", CollabRoleManager, "u-srv-owner"); err != nil {
		t.Fatal(err)
	}
	h := a.ExternalHandler()
	manager := &Principal{UserID: "u-mgr", Role: "user"}

	ext.set(manager, nil)
	var export exportTicketView
	w := do(h, "POST", "/api/v1/servers/survival/world/export", "", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &export); err != nil || w.Code != http.StatusAccepted {
		t.Fatalf("world export = %d %s", w.Code, w.Body.String())
	}
	var upload struct {
		ID string `json:"id"`
	}
	w = do(h, "POST", "/api/v1/servers/survival/files/uploads?path=plugins/a.jar", `{"size":3}`, jsonHeader)
	if err := json.Unmarshal(w.Body.Bytes(), &upload); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", w.Code, w.Body.String())
	}
	status := "/api/v1/exports/" + export.Ticket
	if w := do(h, "GET", status, "", nil); w.Code != http.StatusOK {
		t.Fatalf("the manager's own export = %d %s", w.Code, w.Body.String())
	}

	ext.set(&Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true}, nil)
	if w := do(h, "DELETE", "/api/v1/servers/survival/collaborators/u-mgr", "", nil); w.Code != http.StatusNoContent {
		t.Fatalf("remove collaborator = %d %s", w.Code, w.Body.String())
	}

	ext.set(manager, nil)
	for _, path := range []string{status, status + "/download"} {
		if w := do(h, "GET", path, "", nil); w.Code != http.StatusForbidden {
			t.Errorf("GET %s after the removal = %d %s, want 403", path, w.Code, w.Body.String())
		}
	}
	if _, err := a.FileStage.Status("u-mgr", "survival", upload.ID); !errors.Is(err, fileedit.ErrNotStaged) {
		t.Errorf("the removed manager's upload = %v, want %v", err, fileedit.ErrNotStaged)
	}

	ext.set(&Principal{UserID: "u-srv-owner", Role: "user"}, nil)
	if w := do(h, "DELETE", "/api/v1/servers/survival/exports", "", nil); w.Code != http.StatusNoContent {
		t.Fatalf("end exports = %d %s", w.Code, w.Body.String())
	}
	select {
	case <-a.Exporter.(*fakeExporter).stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the abandoned export kept its Job on the world")
	}
}

type assigningRepo struct {
	*fakeRepo
	during func()
}

func (r assigningRepo) AssignServer(ctx context.Context, name, userID string, expectedOwner *string, res ResourceSpec, allowOver bool) (string, []QuotaExcess, error) {
	r.during()
	return r.fakeRepo.AssignServer(ctx, name, userID, expectedOwner, res, allowOver)
}

func TestAssignmentKeepsARestoreFromStarting(t *testing.T) {
	a, repo, cl, ext := seedCollaboratorFixture(t, "Stopped", false)
	locked := false
	a.Repo = assigningRepo{fakeRepo: repo, during: func() {
		locked = slices.Equal(cl.acquired, []string{"survival:" + maintenance.KindAssignment}) && len(cl.released) == 0
	}}
	ext.set(&Principal{UserID: "u-owner", Role: "owner", ViaAdminAccess: true, ViaSession: true, EmailVerified: true}, nil)
	w := do(a.ExternalHandler(), "POST", "/api/v1/servers/survival/assignment", `{"user_id":"u-stranger"}`, jsonHeader)
	if w.Code != http.StatusOK || !locked || len(cl.released) != 1 {
		t.Fatalf("assignment = %d %s, world locked during the change %v, released %v", w.Code, w.Body.String(), locked, cl.released)
	}

	cl.maintErr["survival"] = &MaintenanceBusyError{Kind: maintenance.KindFileWrite}
	w = do(a.ExternalHandler(), "POST", "/api/v1/servers/survival/assignment", `{"user_id":"u-op"}`, jsonHeader)
	if w.Code != http.StatusConflict || decodeErr(t, w) != "maintenance_in_progress" || repo.owners["survival"].OwnerID != "u-stranger" {
		t.Fatalf("assignment while a file write holds the world = %d %s, owner %q", w.Code, w.Body.String(), repo.owners["survival"].OwnerID)
	}
}

func TestAPIKeysCannotChangeWhoRunsAServer(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Stopped", false)
	if _, err := repo.UpsertServerCollaborator(context.Background(), "survival", "u-srv-owner", "u-op", CollabRoleOperator, "u-owner"); err != nil {
		t.Fatal(err)
	}
	ext.set(&Principal{UserID: "u-owner", Role: "owner", ViaAdminAccess: true, EmailVerified: true, APIKey: "felis_pat_ci"}, nil)
	h := a.ExternalHandler()
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/api/v1/servers/survival/collaborators/u-mgr", `{"role":"manager"}`},
		{"DELETE", "/api/v1/servers/survival/collaborators/u-op", ""},
		{"POST", "/api/v1/servers/survival/assignment", `{"user_id":"u-stranger"}`},
	} {
		if w := do(h, c.method, c.path, c.body, jsonHeader); w.Code != http.StatusForbidden || decodeErr(t, w) != "session_required" {
			t.Errorf("%s %s with an API key = %d %s, want 403 session_required", c.method, c.path, w.Code, w.Body.String())
		}
	}
	list, err := repo.ServerCollaborators(context.Background(), "survival")
	if err != nil || len(list) != 1 || list[0].UserID != "u-op" || repo.owners["survival"].OwnerID != "u-srv-owner" {
		t.Fatalf("after refused calls: collaborators %+v (%v), owner %q", list, err, repo.owners["survival"].OwnerID)
	}
}

func TestCandidateEmailsAreMasked(t *testing.T) {
	a, _, _, _ := seedCollaboratorFixture(t, "Stopped", false)
	w := do(a.ExternalHandler(), "GET", "/api/v1/servers/survival/collaborators", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "s***@example.net") {
		t.Fatalf("list = %d %s, want masked candidate emails", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "stranger@example.net") {
		t.Fatalf("a candidate's full email was returned: %s", w.Body.String())
	}
}

func TestOnlyTheOwnerSeesCollaboratorEmails(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Stopped", false)
	if _, err := repo.UpsertServerCollaborator(context.Background(), "survival", "u-srv-owner", "u-mgr", CollabRoleManager, "u-owner"); err != nil {
		t.Fatal(err)
	}
	h := a.ExternalHandler()
	const path = "/api/v1/servers/survival/collaborators"
	for _, tc := range []struct{ user, role, want string }{
		{"u-owner", "owner", `"mgr@example.net"`},
		{"u-admin", "admin", `"m***@example.net"`},
	} {
		ext.set(&Principal{UserID: tc.user, Role: tc.role, ViaAdminAccess: true, ViaSession: true, EmailVerified: true}, nil)
		for method, w := range map[string]*httptest.ResponseRecorder{
			"GET": do(h, "GET", path, "", nil),
			"PUT": do(h, "PUT", path+"/u-mgr", `{"role":"manager"}`, jsonHeader),
		} {
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.want) {
				t.Errorf("%s as %s = %d %s, want email %s", method, tc.role, w.Code, w.Body.String(), tc.want)
			}
		}
	}
}

func TestOnlyTheOwnerSeesServerOwnerEmails(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Stopped", false)
	repo.owners["survival"] = ServerOwnership{OwnerID: "u-srv-owner", Owner: "srv-owner@example.net", Username: "srvowner"}
	h := a.ExternalHandler()
	for _, tc := range []struct{ user, role, want string }{
		{"u-owner", "owner", `"owner":"srv-owner@example.net"`},
		{"u-admin", "admin", `"owner":"srvowner"`},
	} {
		ext.set(&Principal{UserID: tc.user, Role: tc.role, ViaAdminAccess: true, ViaSession: true, EmailVerified: true}, nil)
		if w := do(h, "GET", "/api/v1/fleet", "", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("fleet as %s = %d %s, want %s", tc.role, w.Code, w.Body.String(), tc.want)
		}
	}
}

func TestAdminCannotRestoreAProtectedServersArchiveElsewhere(t *testing.T) {
	a, repo, cl, ext := seedCollaboratorFixture(t, "Stopped", true)
	repo.backups = append(repo.backups, fakeBackup{
		view: BackupView{ID: "bk-prev", ServerName: "survival", FormerOwner: "u-prev", Status: "present", SizeBytes: 512},
		ref:  "/archives/prev.tar.gz",
	})
	repo.byName["mine"] = &ServerRecord{Name: "mine", OwnerID: "u-admin"}
	cl.byName["mine"] = &ServerInfo{Name: "mine", Phase: "Stopped", DesiredState: string(v1alpha1.DesiredStopped)}
	h := a.ExternalHandler()
	restore := func() *httptest.ResponseRecorder {
		return do(h, "POST", "/api/v1/servers/mine/restore-backup", `{"backup_id":"bk-prev"}`, jsonHeader)
	}
	ext.set(&Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true}, nil)
	if w := restore(); w.Code != http.StatusForbidden {
		t.Fatalf("archive of a protected server = %d %s, want 403", w.Code, w.Body.String())
	}
	repo.byName["survival"].Protected = false
	if w := restore(); w.Code != http.StatusAccepted {
		t.Fatalf("archive of an unprotected server = %d %s, want 202", w.Code, w.Body.String())
	}
}

func TestManagerOnlyReducesAServerWithoutOwner(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"memory":"2Gi","cpu":"1","storage":"10Gi"}`, http.StatusOK},
		{`{"memory":"8Gi"}`, http.StatusForbidden},
		{`{"cpu":"4"}`, http.StatusForbidden},
		{`{"cpu":""}`, http.StatusForbidden},
		{`{"storage":"40Gi"}`, http.StatusForbidden},
	} {
		t.Run(tc.body, func(t *testing.T) {
			a, repo, cl, ext := seedCollaboratorFixture(t, "Stopped", false)
			a.DefaultMode = ModeTeam
			repo.byName["survival"].OwnerID = ""
			repo.collaborators["survival"] = map[string]string{"u-mgr": CollabRoleManager}
			repo.serverResources["survival"] = ResourceSpec{CPUMilli: 2000, MemoryMB: 4096, StorageMB: 20480}
			cl.byName["survival"].Resources.Limits = corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi"),
			}
			ext.set(&Principal{UserID: "u-mgr", Email: "mgr@example.net", Role: "user"}, nil)

			w := do(a.ExternalHandler(), "PATCH", "/api/v1/me/servers/survival", tc.body, jsonHeader)
			if w.Code != tc.want {
				t.Fatalf("status = %d %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			_, patched := cl.patched["survival"]
			if patched != (tc.want == http.StatusOK) {
				t.Fatalf("patched = %v after status %d", patched, w.Code)
			}
			if tc.want == http.StatusForbidden && decodeErr(t, w) != "resize_admin_only" {
				t.Fatalf("body = %s, want resize_admin_only", w.Body.String())
			}
		})
	}
}

func TestOwnerWithoutQuotaOnlyReducesTheServer(t *testing.T) {
	a, repo, cl, ext := seedCollaboratorFixture(t, "Stopped", false)
	repo.serverResources["survival"] = ResourceSpec{CPUMilli: 2000, MemoryMB: 4096, StorageMB: 20480}
	cl.byName["survival"].Resources.Limits = corev1.ResourceList{
		corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi"),
	}
	ext.set(&Principal{UserID: "u-srv-owner", Email: "srv-owner@example.net", Role: "user"}, nil)
	h := a.ExternalHandler()
	for _, body := range []string{`{"memory":"8Gi"}`, `{"cpu":"4"}`, `{"cpu":""}`, `{"storage":"40Gi"}`} {
		w := do(h, "PATCH", "/api/v1/me/servers/survival", body, jsonHeader)
		if w.Code != http.StatusForbidden || decodeErr(t, w) != "resize_no_quota" {
			t.Fatalf("%s = %d %s, want 403 resize_no_quota", body, w.Code, w.Body.String())
		}
	}
	if _, patched := cl.patched["survival"]; patched {
		t.Fatal("a refused raise reached the server")
	}
	w := do(h, "PATCH", "/api/v1/me/servers/survival", `{"memory":"2Gi","cpu":"1","storage":"10Gi"}`, jsonHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("reduce = %d %s, want 200", w.Code, w.Body.String())
	}
}

func TestOperatorConsoleCannotGrantPermissions(t *testing.T) {
	a, repo, _, ext := seedCollaboratorFixture(t, "Running", false)
	_, _ = repo.UpsertServerCollaborator(context.Background(), "survival", "u-srv-owner", "u-op", CollabRoleOperator, "u-srv-owner")
	_, _ = repo.UpsertServerCollaborator(context.Background(), "survival", "u-srv-owner", "u-mgr", CollabRoleManager, "u-srv-owner")
	console := a.Console.(*fakeConsole)
	h := a.ExternalHandler()
	send := func(user, command string) *httptest.ResponseRecorder {
		ext.set(&Principal{UserID: user, Role: "user"}, nil)
		body, _ := json.Marshal(commandRequest{Command: command})
		return do(h, "POST", "/api/v1/servers/survival/command", string(body), jsonHeader)
	}

	for _, command := range []string{
		"say hi",
		"say ask an op to lp you",
		"give opuser stone",
		"whitelist add op",
		"execute as @a run tp op ~ ~ ~",
		"execute as perm run say hi",
		"give op diamond",
		`tellraw @a {"text":"ask an op"}`,
		`tellraw @a {"text":"first line\nsecond line"}`,
		"execute @a ~ ~ ~ say hi",
		"execute positioned 0 64 0 run tp op 1 2 3",
		"data get entity op Health",
		"execute as @a run data get block 0 9 0 Command",
		`data modify entity @e[type=pig,limit=1] CustomName set value "a gift from Bob"`,
		"summon pig ~ ~ ~ {CustomName:'Bob'}",
		"clone 0 0 0 1 1 1 5 5 5",
		"schedule function pack:tick 1t",
	} {
		if w := send("u-op", command); w.Code != http.StatusOK {
			t.Fatalf("operator %q = %d %s", command, w.Code, w.Body.String())
		}
	}
	for _, command := range []string{
		"op opuser",
		"/minecraft:deop srvowner",
		"LP user opuser permission set *",
		"execute as @a run luckperms:luckperms user opuser parent set admin",
		"return run op opuser",
		"minecraft:return run lp user opuser permission set *",
		"sudo srvowner op opuser",
		"sudo srvowner c:/op opuser",
		`cmi sudo srvowner "lp user opuser permission set *"`,
		"pex user opuser add *",
		"execute if score run kill matches 1 run op opuser",
		"execute run cmi op opuser run say hi",
		`tellraw @a {"text":"free","clickEvent":{"action":"run_command","value":"/op opuser"}}`,
		`tellraw @a {"text":"free","clickEvent":{"action":"run_comman\u0064","value":"/op opuser"}}`,
		`give @a stone[custom_name={text:"x",click_event:{action:"run_command",command:"/op opuser"}}]`,
		`setblock 0 9 0 command_block{CustomName:'"a run kill b"',Command:"op opuser"}`,
		`setblock 0 9 0 command_block{Command:"\u006fp opuser"}`,
		`data modify block 0 9 0 Command set value "op opuser"`,
		"execute @p ~ ~ ~ op opuser",
		"execute @p ~ ~ ~ op run",
		"execute @p ~ ~ ~ detect ~ ~-1 ~ stone 0 op run",
		"/minecraft:EXECUTE @p 0 64 -3.5 op run",
		`"Execute" @p ~ ~ ~ op run`,
		"execute as ~ ~ ~ op run",
		`setblock 0 9 0 command_block{Command:"op\sopuser"}`,
		`summon command_block_minecart ~ ~ ~ {Command:"op\sopuser"}`,
		`summon pig ~ ~ ~ {Tags:["op opuser"]}`,
		`give @a written_book{pages:["{\"text\":\"x\",\"clickEvent\":{\"action\":\"run_command\",\"value\":\"/op opuser\"}}"]}`,
		`data modify storage a:b v set value "xop opuser"`,
		`data merge storage a:b {v:"xop opuser"}`,
		"data modify block 0 9 0 Command set string storage a:b v 1",
		"execute positioned 0 9 0 run data modify block ~ ~ ~ Command set from storage a:b v",
		"data modify entity @e[type=command_block_minecart,limit=1] Command set string entity @p CustomName 1",
		`setblock 0 8 0 command_block{Command:"data modify block 0 9 0 Command set string storage a:b v 1"}`,
	} {
		before := console.calls
		if w := send("u-op", command); w.Code != http.StatusForbidden || decodeErr(t, w) != "permission_command_needs_manager" {
			t.Fatalf("operator %q = %d %s, want 403 permission_command_needs_manager", command, w.Code, w.Body.String())
		}
		if console.calls != before {
			t.Fatalf("operator %q reached the console", command)
		}
	}
	if w := send("u-mgr", "op opuser"); w.Code != http.StatusOK || console.gotCommand != "op opuser" {
		t.Fatalf("manager op = %d %s (sent %q)", w.Code, w.Body.String(), console.gotCommand)
	}
}
