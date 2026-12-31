package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	"github.com/BurntSushi/toml"
)

type programFixture struct {
	api     *API
	repo    *fakeRepo
	cluster *fakeCluster
	files   *memFiles
}

// newProgramFixture has the server "mine" and the stopped program "tunnel", both recorded with the ordinary user u1 as owner.
func newProgramFixture() *programFixture {
	repo, cluster := newFakeRepo(), newFakeCluster()
	repo.linked["u1"] = true
	repo.settings[selfServiceQuotaKey] = []byte(`{"enabled":true}`)
	for _, name := range []string{"mine", "tunnel"} {
		repo.byName[name] = &ServerRecord{Name: name, OwnerID: "u1", Program: name == "tunnel"}
		cluster.byName[name] = &ServerInfo{Name: name, Subdomain: name, DesiredState: "Stopped", Phase: "Stopped"}
	}
	cluster.byName["tunnel"].Program = &v1alpha1.ProgramSpec{CommandLine: "frpc -c frpc.toml"}
	files := &memFiles{files: map[string][]byte{"frpc.toml": []byte(`serverAddr = "frp.example.net"`)}}
	a := newTestAPI(repo, cluster)
	a.Files, a.TunnelEntry = files, "felis-velocity.felis:25566"
	return &programFixture{api: a, repo: repo, cluster: cluster, files: files}
}

func (f *programFixture) as(user, role string) http.Handler {
	f.api.External = staticExternal{p: &Principal{UserID: user, Role: role, ViaAdminAccess: role != "user"}}
	return f.api.ExternalHandler()
}

func onProgram(pattern string) string {
	return strings.NewReplacer("{name}", "tunnel", "{player}", "Notch", "{uuid}", steveUUID, "{id}", "1", "{user_id}", "u9").Replace(pattern)
}

func TestOrdinaryUsersNeverTouchAProgramEvenAsItsOwner(t *testing.T) {
	f := newProgramFixture()
	h := f.as("u1", "user")
	for _, rt := range f.api.externalAPIRoutes() {
		if !strings.HasPrefix(rt.Pattern, "/api/v1/servers/{name}") && !strings.HasPrefix(rt.Pattern, "/api/v1/programs") && !strings.HasPrefix(rt.Pattern, "/api/v1/me/servers/{name}") {
			continue
		}
		w := do(h, rt.Method, onProgram(rt.Pattern), `{}`, jsonHeader)
		if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "program") {
			t.Errorf("%s %s answered %d %s, want a refusal that says nothing about programs", rt.Method, rt.Pattern, w.Code, w.Body)
		}
	}
	create := `{"name":"new","image":"docker.io/library/nginx:1.29","memory":"128Mi","storage":"1Gi"}`
	if w := do(h, "POST", "/api/v1/programs", create, jsonHeader); w.Code != http.StatusForbidden {
		t.Errorf("creating a program answered %d %s", w.Code, w.Body)
	}
	if len(f.cluster.created) != 0 || len(f.cluster.patched) != 0 || f.files.writes != 0 {
		t.Errorf("refused requests created %v, changed %v and wrote %d files", f.cluster.created, f.cluster.patched, f.files.writes)
	}
}

func TestAdminsChangeAnyProgramThatIsNotProtected(t *testing.T) {
	const change = `{"commandLine":"apt-get install -y curl && ./run.sh","runAs":"0:0"}`
	f := newProgramFixture()
	h := f.as("a1", "admin")
	if w := do(h, "PATCH", "/api/v1/programs/tunnel", change, jsonHeader); w.Code != http.StatusOK || f.cluster.patched["tunnel"].Program == nil {
		t.Errorf("changing a program answered %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", "/api/v1/programs/mine", change, jsonHeader); w.Code != http.StatusNotFound {
		t.Errorf("changing a game server as a program answered %d %s", w.Code, w.Body)
	}

	delete(f.cluster.patched, "tunnel")
	f.repo.byName["tunnel"].Protected = true
	if w := do(h, "PATCH", "/api/v1/programs/tunnel", change, jsonHeader); w.Code != http.StatusForbidden {
		t.Errorf("changing a protected program answered %d %s", w.Code, w.Body)
	}
	if w := do(h, "PUT", "/api/v1/programs/tunnel/frp", `{"serverAddr":"frp.example.net","serverPort":7000,"revision":"","tunnels":[]}`, jsonHeader); w.Code != http.StatusForbidden {
		t.Errorf("changing the tunnels of a protected program answered %d %s", w.Code, w.Body)
	}
	if len(f.cluster.patched) != 0 || f.files.writes != 0 {
		t.Error("a protected program was changed")
	}
}

func TestProgramsReachNoGamePortWhereAPlayerCouldBeImpersonated(t *testing.T) {
	f := newProgramFixture()
	f.repo.owners["survival"] = ServerOwnership{}
	f.repo.owners["vault"] = ServerOwnership{Protected: true}
	if err := f.api.SyncProgramAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := []string{naming.SystemLobbyServer, naming.SystemLoginServer, "vault"}; !slices.Equal(slices.Sorted(slices.Values(f.cluster.closedGames)), slices.Sorted(slices.Values(want))) {
		t.Errorf("closed to programs: %v, want %v", f.cluster.closedGames, want)
	}
}

func TestSavingTunnelsKeepsTheRestOfTheFile(t *testing.T) {
	const byHand = `
serverAddr = "old.example.net"
serverPort = 7001
loginFailExit = true
includes = ["more.toml"]

[auth]
method = "token"
token = "sesame"
additionalScopes = ["HeartBeats"]

[transport]
protocol = "quic"

[[proxies]]
name = "map"
type = "tcp"
localIP = "mine"
localPort = 8123
remotePort = 8123
[proxies.transport]
bandwidthLimit = "1MB"

[[proxies]]
name = "site"
type = "http"
localIP = "mine"
localPort = 80
customDomains = ["www.example.net"]

[[proxies]]
name = "gone"
type = "udp"
localIP = "mine"
localPort = 19132
remotePort = 19132
`
	f := newProgramFixture()
	f.files.files["frpc.toml"] = []byte(byHand)
	h := f.as("a1", "admin")

	w := do(h, "GET", "/api/v1/programs/tunnel/frp", "", nil)
	if strings.Contains(w.Body.String(), "sesame") {
		t.Errorf("reading the tunnels gives the token away: %s", w.Body)
	}
	var read frpSettings
	if err := json.Unmarshal(w.Body.Bytes(), &read); err != nil || w.Code != http.StatusOK {
		t.Fatalf("reading answered %d %s", w.Code, w.Body)
	}
	body := `{"serverAddr":"new.example.net","serverPort":7000,"revision":"` + read.Revision + `","tunnels":[{"name":"map","protocol":"tcp","host":"mine","port":8100,"remotePort":8123}]}`
	if w := do(h, "PUT", "/api/v1/programs/tunnel/frp", body, jsonHeader); w.Code != http.StatusOK {
		t.Fatalf("saving answered %d %s", w.Code, w.Body)
	}

	var saved struct {
		ServerAddr    string
		ServerPort    int
		LoginFailExit bool
		Includes      []string
		Auth          struct {
			Token            string
			AdditionalScopes []string
		}
		Transport struct{ Protocol string }
		Proxies   []struct {
			Name          string
			LocalPort     int
			CustomDomains []string
			Transport     struct{ BandwidthLimit string }
		}
	}
	if _, err := toml.Decode(string(f.files.files["frpc.toml"]), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ServerAddr != "new.example.net" || saved.ServerPort != 7000 {
		t.Errorf("the frp server is %s:%d", saved.ServerAddr, saved.ServerPort)
	}
	if !saved.LoginFailExit || !slices.Equal(saved.Includes, []string{"more.toml"}) || saved.Transport.Protocol != "quic" ||
		saved.Auth.Token != "sesame" || !slices.Equal(saved.Auth.AdditionalScopes, []string{"HeartBeats"}) {
		t.Errorf("settings the form does not cover were lost: %+v", saved)
	}
	if len(saved.Proxies) != 2 {
		t.Fatalf("proxies = %+v, want site and map", saved.Proxies)
	}
	site, tunnel := saved.Proxies[0], saved.Proxies[1]
	if site.Name != "site" || !slices.Equal(site.CustomDomains, []string{"www.example.net"}) {
		t.Errorf("a proxy the form does not cover was changed: %+v", site)
	}
	if tunnel.Name != "map" || tunnel.LocalPort != 8100 || tunnel.Transport.BandwidthLimit != "1MB" {
		t.Errorf("the edited tunnel lost a setting: %+v", tunnel)
	}

	if w := do(h, "PUT", "/api/v1/programs/tunnel/frp", body, jsonHeader); w.Code != http.StatusConflict || decodeErr(t, w) != "file_changed" {
		t.Errorf("saving over a newer file answered %d %s", w.Code, w.Body)
	}
}

func TestGameRoutesRefusePrograms(t *testing.T) {
	refused := []string{
		"POST /api/v1/servers/{name}/claim", "POST /api/v1/servers/{name}/command",
		"GET /api/v1/servers/{name}/assignment", "POST /api/v1/servers/{name}/assignment",
		"GET /api/v1/servers/{name}/collaborators", "PUT /api/v1/servers/{name}/collaborators/{user_id}", "DELETE /api/v1/servers/{name}/collaborators/{user_id}",
		"POST /api/v1/servers/{name}/access/whitelist", "PUT /api/v1/servers/{name}/access/whitelist", "GET /api/v1/servers/{name}/access/whitelist",
		"GET /api/v1/servers/{name}/access/sources", "GET /api/v1/servers/{name}/access/players", "POST /api/v1/servers/{name}/access/kick",
		"POST /api/v1/servers/{name}/access/ban", "GET /api/v1/servers/{name}/access/ban", "POST /api/v1/servers/{name}/access/permission",
		"POST /api/v1/servers/{name}/access/group", "GET /api/v1/servers/{name}/access/luckperms/{player}",
		"GET /api/v1/servers/{name}/allowlist", "PUT /api/v1/servers/{name}/allowlist/{uuid}", "GET /api/v1/servers/{name}/extensions",
		"GET /api/v1/servers/{name}/config/paper-global", "PATCH /api/v1/servers/{name}/config/paper-global",
		"POST /api/v1/internal/servers/{name}/ready", "POST /api/v1/internal/servers/{name}/join-event",
		"POST /api/v1/internal/servers/{name}/wake", "POST /api/v1/internal/servers/{name}/claim", "GET /api/v1/internal/servers/{name}/menu",
	}
	f := newProgramFixture()
	external, internal := f.as("o1", "owner"), f.api.InternalHandler()
	for _, rt := range slices.Concat(f.api.externalAPIRoutes(), f.api.internalAPIRoutes()) {
		if !strings.Contains(rt.Pattern, "servers/{name}/") {
			continue
		}
		h := external
		if len(rt.Callers) > 0 {
			h = internal
		}
		route := rt.Method + " " + rt.Pattern
		w := do(h, rt.Method, onProgram(rt.Pattern), `{}`, jsonHeader)
		if got, want := strings.Contains(w.Body.String(), `"not_for_programs"`), slices.Contains(refused, route); got != want {
			t.Errorf("%s on a program answered %d %s, refused as a game route: %v, want %v", route, w.Code, w.Body, got, want)
		}
	}
}
