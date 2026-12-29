package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"felis.lolicon.best/internal/fileedit"
)

const (
	steveUUID = "069a79f4-44e9-4726-a5be-fca90e38aaf5"
	alexUUID  = "853c80ef-3c37-49fd-aa49-938b674adae6"
	// Unix 1_700_000_000 (the test clock) is 2023-11-14, so this cache row is still fresh.
	freshExpiry = "2023-12-14 00:00:00 +0000"
)

// memFiles is a world volume whose writes compare-and-swap like the real file editor.
type memFiles struct {
	fakeFileEditor
	files  map[string][]byte
	writes int
	// beforeWrite runs once, ahead of the first write, as another writer would.
	beforeWrite func(files map[string][]byte)
}

func fileSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func (m *memFiles) Read(_ context.Context, _, path string) ([]byte, string, error) {
	b, ok := m.files[path]
	if !ok {
		return nil, "", fileedit.ErrNotFound
	}
	return append([]byte(nil), b...), fileSum(b), nil
}

// Write saves even for a caller that stopped waiting, as the real editor's job does.
func (m *memFiles) Write(ctx context.Context, _, path string, content []byte, expect string, createOnly bool) (string, error) {
	if hook := m.beforeWrite; hook != nil {
		m.beforeWrite = nil
		hook(m.files)
	}
	cur, exists := m.files[path]
	if createOnly && exists {
		return "", fileedit.ErrExists
	}
	if expect != "" && (!exists || fileSum(cur) != expect) {
		return "", fileedit.ErrConflict
	}
	m.files[path] = append([]byte(nil), content...)
	m.writes++
	return fileSum(content), ctx.Err()
}

func mkStoppedAccess(t *testing.T) (*API, *fakeRepo, *memFiles) {
	t.Helper()
	api, repo, cl, _ := mkAccess(t)
	cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: "Stopped", DesiredState: "Stopped"}
	files := &memFiles{files: map[string][]byte{
		"usercache.json": []byte(`[{"name":"Steve","uuid":"` + steveUUID + `","expiresOn":"` + freshExpiry + `"}]`),
	}}
	api.Files = files
	return api, repo, files
}

func listFile(t *testing.T, files *memFiles, path string) []map[string]any {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal(files.files[path], &rows); err != nil {
		t.Fatalf("%s is not a JSON array: %v (%q)", path, err, files.files[path])
	}
	return rows
}

func TestAccessListEditPermissions(t *testing.T) {
	cases := []struct {
		name      string
		p         *Principal
		role      string
		protected bool
		want      int
	}{
		{"operator collaborator", &Principal{UserID: "op1", Role: "user"}, CollabRoleOperator, false, http.StatusOK},
		{"view-only admin on a protected server", &Principal{UserID: "ad1", Role: "admin", ViaAdminAccess: true}, "", true, http.StatusForbidden},
		{"stranger", &Principal{UserID: "stranger", Role: "user"}, "", false, http.StatusForbidden},
	}
	routes := []struct{ path, body, file string }{
		{"/api/v1/servers/survival/access/whitelist", `{"action":"add","player":"Steve","joined":true}`, "whitelist.json"},
		{"/api/v1/servers/survival/access/ban", `{"action":"ban","player":"Steve","joined":true}`, "banned-players.json"},
	}
	for _, tc := range cases {
		for _, rt := range routes {
			t.Run(tc.name+" "+rt.file, func(t *testing.T) {
				api, repo, files := mkStoppedAccess(t)
				if tc.role != "" {
					repo.collaborators["survival"] = map[string]string{tc.p.UserID: tc.role}
				}
				repo.byName["survival"].Protected = tc.protected
				api.External = staticExternal{p: tc.p}
				w := do(api.ExternalHandler(), "POST", rt.path, rt.body, nil)
				if w.Code != tc.want {
					t.Fatalf("code = %d body %s, want %d", w.Code, w.Body.String(), tc.want)
				}
				if tc.want != http.StatusOK {
					if files.writes != 0 {
						t.Fatalf("a refused caller changed %s", rt.file)
					}
					return
				}
				rows := listFile(t, files, rt.file)
				if len(rows) != 1 || rows[0]["uuid"] != steveUUID || rows[0]["name"] != "Steve" {
					t.Fatalf("%s = %v, want Steve's usercache UUID", rt.file, rows)
				}
			})
		}
	}
}

func TestWhitelistSwitchKeepsTheOtherSettingsAndRefusesStrangers(t *testing.T) {
	const before = "motd=Hello\nwhite-list=true\nmax-players=5\nwhite-list=false\nlevel-seed=42"
	cases := []struct {
		name, props, want string
		p                 *Principal
		code              int
	}{
		{"owner", before, "motd=Hello\nwhite-list=true\nmax-players=5\nwhite-list=true\nlevel-seed=42", accessOwner, http.StatusOK},
		{"owner without the setting", "level-seed=42", "level-seed=42\nwhite-list=true\n", accessOwner, http.StatusOK},
		{"stranger", before, before, &Principal{UserID: "stranger", Role: "user"}, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api, _, files := mkStoppedAccess(t)
			files.files[serverPropsFile] = []byte(tc.props)
			api.External = staticExternal{p: tc.p}
			w := do(api.ExternalHandler(), "PUT", "/api/v1/servers/survival/access/whitelist", `{"enabled":true}`, nil)
			if w.Code != tc.code {
				t.Fatalf("code = %d body %s, want %d", w.Code, w.Body.String(), tc.code)
			}
			if got := string(files.files[serverPropsFile]); got != tc.want {
				t.Fatalf("server.properties = %q, want %q", got, tc.want)
			}
		})
	}
}

// rewritingConsole answers a command as the game does, by writing server.properties from its memory.
type rewritingConsole struct {
	Console
	files  *memFiles
	memory string
}

func (c rewritingConsole) RunCommand(context.Context, string, string) (string, error) {
	c.files.files[serverPropsFile] = []byte(c.memory)
	return "Whitelist is now turned on", nil
}

func TestWhitelistSwitchKeepsSettingsWaitingForARestart(t *testing.T) {
	api, _, files := mkStoppedAccess(t)
	api.Cluster.(*fakeCluster).byName["survival"] = &ServerInfo{Name: "survival", Phase: "Running", DesiredState: "Running", Ready: true}
	files.files[serverPropsFile] = []byte("max-players=50\nwhite-list=false\n")
	api.Console = rewritingConsole{files: files, memory: "#Minecraft server properties\nmax-players=20\nwhite-list=true\n"}
	api.External = staticExternal{p: accessOwner}
	w := do(api.ExternalHandler(), "PUT", "/api/v1/servers/survival/access/whitelist", `{"enabled":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("code = %d body %s", w.Code, w.Body.String())
	}
	if got, want := string(files.files[serverPropsFile]), "max-players=50\nwhite-list=true\n"; got != want {
		t.Fatalf("server.properties = %q, want %q", got, want)
	}
}

func TestWhitelistEditKeepsEntriesItDoesNotShow(t *testing.T) {
	api, _, files := mkStoppedAccess(t)
	api.External = staticExternal{p: accessOwner}
	legacy := map[string]any{"name": "OldName"}
	extra := map[string]any{"uuid": alexUUID, "name": "Alex", "note": "kept by a plugin"}
	seed, _ := json.Marshal([]any{legacy, extra})
	files.files["whitelist.json"] = seed

	w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/whitelist",
		`{"action":"add","player":"Steve","joined":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("add: code = %d body %s", w.Code, w.Body.String())
	}
	want := []map[string]any{legacy, extra, {"uuid": steveUUID, "name": "Steve"}}
	if got := listFile(t, files, "whitelist.json"); !reflect.DeepEqual(got, want) {
		t.Fatalf("after add whitelist.json = %v, want %v", got, want)
	}

	w = do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/whitelist",
		`{"action":"remove","uuid":"`+alexUUID+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("remove: code = %d body %s", w.Code, w.Body.String())
	}
	want = []map[string]any{legacy, {"uuid": steveUUID, "name": "Steve"}}
	if got := listFile(t, files, "whitelist.json"); !reflect.DeepEqual(got, want) {
		t.Fatalf("after remove whitelist.json = %v, want %v", got, want)
	}
}

func TestWhitelistEditKeepsConcurrentChange(t *testing.T) {
	for _, existing := range []bool{true, false} {
		name := "file missing"
		if existing {
			name = "file present"
		}
		t.Run(name, func(t *testing.T) {
			api, _, files := mkStoppedAccess(t)
			api.External = staticExternal{p: accessOwner}
			if existing {
				files.files["whitelist.json"] = []byte("[]")
			}
			alex := map[string]any{"uuid": alexUUID, "name": "Alex"}
			files.beforeWrite = func(fs map[string][]byte) {
				fs["whitelist.json"], _ = json.Marshal([]any{alex})
			}

			w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/whitelist",
				`{"action":"add","player":"Steve","joined":true}`, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("code = %d body %s", w.Code, w.Body.String())
			}
			want := []map[string]any{alex, {"uuid": steveUUID, "name": "Steve"}}
			if got := listFile(t, files, "whitelist.json"); !reflect.DeepEqual(got, want) {
				t.Fatalf("whitelist.json = %v, want the other writer's Alex kept and Steve added", got)
			}
		})
	}
}

// savingConsole lets the game write its own list over the file ahead of the first reload.
type savingConsole struct {
	fakeConsole
	files map[string][]byte
	own   []byte
}

func (c *savingConsole) RunCommand(ctx context.Context, name, command string) (string, error) {
	if c.own != nil {
		c.files["whitelist.json"], c.own = c.own, nil
	}
	return c.fakeConsole.RunCommand(ctx, name, command)
}

func TestWhitelistEditSurvivesTheGameSavingItsOwnList(t *testing.T) {
	api, _, files := mkStoppedAccess(t)
	api.Cluster.(*fakeCluster).byName["survival"] = &ServerInfo{Name: "survival", Phase: "Running", DesiredState: "Running", Ready: true}
	alex := map[string]any{"uuid": alexUUID, "name": "Alex"}
	own, _ := json.Marshal([]any{alex})
	api.Console = &savingConsole{files: files.files, own: own}
	api.External = staticExternal{p: accessOwner}

	w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/whitelist",
		`{"action":"add","player":"Steve","joined":true}`, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"applied":"live"`) {
		t.Fatalf("code = %d body %s, want 200 applied live", w.Code, w.Body.String())
	}
	want := []map[string]any{alex, {"uuid": steveUUID, "name": "Steve"}}
	if got := listFile(t, files, "whitelist.json"); !reflect.DeepEqual(got, want) {
		t.Fatalf("whitelist.json = %v, want the game's Alex kept and Steve added", got)
	}
}

func TestBanUsesTheUUIDTheGameGivesThePlayer(t *testing.T) {
	// A game without forwarded identities logged this UUID when Notch joined.
	const offlineNotch = "b50ad385-829d-3141-a216-7e7d7539ba7f"
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"069a79f444e94726a5befca90e38aaf5","name":"Notch"}]`))
	}))
	defer source.Close()
	cases := []struct {
		name    string
		info    ServerInfo
		cache   string
		offline bool
	}{
		{"vanilla", ServerInfo{Software: &ServerSoftware{Type: "vanilla", Forwarding: "none"}}, "", true},
		{"old Paper", ServerInfo{Software: &ServerSoftware{Type: "paper", Forwarding: "none"}}, "", true},
		{"old Paper with legacy forwarding", ServerInfo{LegacyForwarding: true,
			Software: &ServerSoftware{Type: "paper", Forwarding: "none"}}, "", false},
		{"Paper", ServerInfo{Software: &ServerSoftware{Type: "paper", Forwarding: "velocity"}}, "", false},
		{"custom jar", ServerInfo{Software: &ServerSoftware{Type: "custom", Forwarding: "none"}},
			`[{"name":"Notch","uuid":"` + offlineNotch + `"}]`, true},
		{"custom jar that forwards", ServerInfo{Software: &ServerSoftware{Type: "custom", Forwarding: "none"}},
			`[{"name":"Steve","uuid":"` + steveUUID + `"}]`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api, _, files := mkStoppedAccess(t)
			api.External = staticExternal{p: accessOwner}
			api.AuthSources = []AuthSource{{Tag: "skins", APIURL: source.URL}}
			tc.info.Name, tc.info.Phase, tc.info.DesiredState = "survival", "Stopped", "Stopped"
			api.Cluster.(*fakeCluster).byName["survival"] = &tc.info
			files.files["usercache.json"] = []byte(tc.cache)

			w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/ban",
				`{"action":"ban","player":"Notch","source":"skins"}`, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("code = %d body %s", w.Code, w.Body.String())
			}
			rows := listFile(t, files, "banned-players.json")
			if len(rows) != 1 || (rows[0]["uuid"] == offlineNotch) != tc.offline {
				t.Fatalf("banned-players.json = %v, want the offline UUID %t", rows, tc.offline)
			}
		})
	}
}

func TestBanReplacesATemporaryBan(t *testing.T) {
	api, _, files := mkStoppedAccess(t)
	api.External = staticExternal{p: accessOwner}
	files.files["banned-players.json"] = []byte(`[{"uuid":"` + steveUUID + `","name":"Steve","created":"2023-10-01 00:00:00 +0000",` +
		`"source":"Server","expires":"2023-10-02 00:00:00 +0000","reason":"griefing"}]`)

	w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/ban", `{"action":"ban","player":"Steve","joined":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("code = %d body %s", w.Code, w.Body.String())
	}
	if rows := listFile(t, files, "banned-players.json"); len(rows) != 1 || rows[0]["uuid"] != steveUUID || rows[0]["expires"] != "forever" {
		t.Fatalf("banned-players.json = %v, want one ban of Steve without an end", rows)
	}
}

// banConsole answers like a game that refuses to ban a listed player.
type banConsole struct {
	fakeConsole
	files       map[string][]byte
	keepsTheBan bool
}

func (c *banConsole) RunCommand(_ context.Context, _, command string) (string, error) {
	_, listed := c.files["banned-players.json"]
	switch {
	case command == "ban Steve" && listed:
		return "Nothing changed. The player is already banned", nil
	case command == "ban Steve":
		c.list("forever")
		return "Banned Steve: Banned by an operator.", nil
	case command == "pardon Steve" && listed && !c.keepsTheBan:
		delete(c.files, "banned-players.json")
		return "Unbanned Steve", nil
	}
	return "Nothing changed. The player isn't banned", nil
}

func (c *banConsole) list(expires string) {
	c.files["banned-players.json"] = []byte(`[{"uuid":"` + steveUUID + `","name":"Steve","expires":"` + expires + `"}]`)
}

func TestRunningBanReplacesATemporaryBan(t *testing.T) {
	for _, tc := range []struct {
		name        string
		keepsTheBan bool
		want        int
		expires     string
	}{
		{"pardoned", false, http.StatusOK, "forever"},
		{"pardon refused", true, http.StatusConflict, "2023-12-01 00:00:00 +0000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, _, files := mkStoppedAccess(t)
			api.Cluster.(*fakeCluster).byName["survival"] = &ServerInfo{Name: "survival", Phase: "Running", DesiredState: "Running", Ready: true}
			api.External = staticExternal{p: accessOwner}
			console := &banConsole{files: files.files, keepsTheBan: tc.keepsTheBan}
			console.list("2023-12-01 00:00:00 +0000")
			api.Console = console

			w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/ban", `{"action":"ban","player":"Steve","joined":true}`, nil)
			if w.Code != tc.want || (tc.want == http.StatusOK && !strings.Contains(w.Body.String(), `"changed":true`)) {
				t.Fatalf("code = %d body %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			if rows := listFile(t, files, "banned-players.json"); len(rows) != 1 || rows[0]["expires"] != tc.expires {
				t.Fatalf("banned-players.json = %v, want a ban until %s", rows, tc.expires)
			}
		})
	}
}

func TestBanDuringABackupReachesOnlyARunningGame(t *testing.T) {
	for state, want := range map[string]int{"Running": http.StatusOK, "Stopped": http.StatusConflict} {
		t.Run(state, func(t *testing.T) {
			api, _, files := mkStoppedAccess(t)
			cl := api.Cluster.(*fakeCluster)
			cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: state, DesiredState: state, Ready: state == "Running"}
			cl.fileAccessErr = &MaintenanceBusyError{Kind: "backup"}
			api.External = staticExternal{p: accessOwner}
			console := &banConsole{files: files.files}
			console.list("2023-12-01 00:00:00 +0000")
			api.Console = console

			w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/ban", `{"action":"ban","player":"Steve","joined":true}`, nil)
			banned := listFile(t, files, "banned-players.json")[0]["expires"] == "forever"
			if w.Code != want || banned != (want == http.StatusOK) {
				t.Fatalf("code = %d body %s, banned %v; want %d", w.Code, w.Body.String(), banned, want)
			}
		})
	}
}

func TestWhitelistEditReachesGameAfterClientLeaves(t *testing.T) {
	api, _, cl, console := mkAccess(t)
	cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: "Running", DesiredState: "Running", Ready: true}
	files := &memFiles{files: map[string][]byte{
		"usercache.json": []byte(`[{"name":"Steve","uuid":"` + steveUUID + `","expiresOn":"` + freshExpiry + `"}]`),
	}}
	api.Files = files
	api.External = staticExternal{p: accessOwner}
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	files.beforeWrite = func(map[string][]byte) { leave() }

	r := httptest.NewRequest("POST", "/api/v1/servers/survival/access/whitelist",
		strings.NewReader(`{"action":"add","player":"Steve","joined":true}`)).WithContext(ctx)
	api.ExternalHandler().ServeHTTP(httptest.NewRecorder(), r)

	if rows := listFile(t, files, "whitelist.json"); len(rows) != 1 || rows[0]["uuid"] != steveUUID {
		t.Fatalf("whitelist.json = %v, want Steve saved", rows)
	}
	if console.gotCommand != "whitelist reload" {
		t.Fatalf("after the save the game was sent %q, want whitelist reload", console.gotCommand)
	}
}

func TestRunningBanRefusesAmbiguousName(t *testing.T) {
	cases := []struct {
		name  string
		cache string
	}{
		{"no record", `[]`},
		{"expired record", `[{"name":"Steve","uuid":"` + steveUUID + `","expiresOn":"2023-10-01 00:00:00 +0000"}]`},
		{"name also maps to another player", `[{"name":"Steve","uuid":"` + steveUUID + `","expiresOn":"` + freshExpiry + `"},` +
			`{"name":"steve","uuid":"` + alexUUID + `","expiresOn":"2023-01-01 00:00:00 +0000"}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api, _, cl, console := mkAccess(t)
			cl.byName["survival"] = &ServerInfo{Name: "survival", Phase: "Running", DesiredState: "Running", Ready: true}
			api.Files = &memFiles{files: map[string][]byte{"usercache.json": []byte(tc.cache)}}
			api.External = staticExternal{p: accessOwner}
			w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/access/ban",
				`{"action":"pardon","uuid":"`+steveUUID+`"}`, nil)
			if w.Code != http.StatusConflict || errCode(w.Body.Bytes()) != "ban_needs_stop" {
				t.Fatalf("code = %d body %s, want 409 ban_needs_stop", w.Code, w.Body.String())
			}
			if console.calls != 0 {
				t.Fatalf("the game was sent %q for a name it may resolve to someone else", console.gotCommand)
			}
		})
	}
}
