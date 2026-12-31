package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"github.com/BurntSushi/toml"
)

const tunnelEntry = "felis-velocity.felis:25566"

type programFixture struct {
	api     *API
	repo    *fakeRepo
	cluster *fakeCluster
	files   *memFiles
}

// newProgramFixture has u1 with a server of their own, u2 with another one, and u1's stopped frp client "tunnel".
func newProgramFixture(granted v1alpha1.ProgramReach) *programFixture {
	repo, cluster := newFakeRepo(), newFakeCluster()
	repo.linked["u1"] = true
	repo.settings[selfServiceQuotaKey] = []byte(`{"enabled":true}`)
	for name, owner := range map[string]string{"mine": "u1", "theirs": "u2", "tunnel": "u1"} {
		repo.byName[name] = &ServerRecord{Name: name, OwnerID: owner, Program: name == "tunnel"}
		cluster.byName[name] = &ServerInfo{Name: name, Subdomain: name, DesiredState: "Stopped", Phase: "Stopped"}
	}
	cluster.byName["tunnel"].Program = &v1alpha1.ProgramSpec{Kind: v1alpha1.ProgramFrpc, Reach: granted}
	files := &memFiles{files: map[string][]byte{}}
	a := newTestAPI(repo, cluster)
	a.Files, a.RuntimeRegistry, a.TunnelEntry = files, "registry.test:5000", tunnelEntry
	return &programFixture{api: a, repo: repo, cluster: cluster, files: files}
}

func (f *programFixture) as(user, role string) http.Handler {
	f.api.External = staticExternal{p: &Principal{UserID: user, Role: role, ViaAdminAccess: role != "user"}}
	return f.api.ExternalHandler()
}

func TestOrdinaryUsersCreateOnlyTheTemplatesAndReachOnlyTheirOwnServers(t *testing.T) {
	for _, c := range []struct {
		name, fields, refusal string
	}{
		{"an frp client", `"kind":"frpc"`, ""},
		{"an uploaded jar", `"kind":"jar","java":21,"jar":"proxy.jar"`, ""},
		{"a jar outside the files", `"kind":"jar","java":21,"jar":"../../proxy.jar"`, "bad_program"},
		{"any image", `"kind":"image","image":"docker.io/library/nginx:1.29"`, "program_staff_only"},
		{"their own server", `"kind":"frpc","reach":{"servers":["mine"]}`, ""},
		{"a server of somebody else", `"kind":"frpc","reach":{"servers":["theirs"]}`, "reach_foreign_server"},
		{"the game entry", `"kind":"frpc","reach":{"gameEntry":true}`, "reach_staff_only"},
		{"a private network", `"kind":"frpc","reach":{"cidrs":["192.168.1.0/24"]}`, "reach_staff_only"},
		{"a node of their choice", `"kind":"frpc","nodeName":"worker"`, "forbidden"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newProgramFixture(v1alpha1.ProgramReach{})
			w := do(f.as("u1", "user"), "POST", "/api/v1/programs", `{"name":"new","memory":"128Mi","storage":"1Gi",`+c.fields+`}`, jsonHeader)
			if c.refusal != "" {
				if w.Code < 400 || decodeErr(t, w) != c.refusal {
					t.Errorf("answered %d %s, want %s", w.Code, w.Body, c.refusal)
				}
				if _, created := f.cluster.created["new"]; created {
					t.Error("the refused program was created")
				}
				return
			}
			if w.Code != http.StatusCreated {
				t.Fatalf("answered %d %s", w.Code, w.Body)
			}
			if rec := f.repo.byName["new"]; rec == nil || rec.OwnerID != "u1" || !rec.Program {
				t.Errorf("the program is recorded as %+v, want a program of u1", rec)
			}
		})
	}
}

func TestOrdinaryUsersCannotWidenAProgram(t *testing.T) {
	granted := v1alpha1.ProgramReach{CIDRs: []string{"192.168.0.0/24"}}
	for _, c := range []struct{ name, body, refusal string }{
		{"another image", `{"image":"docker.io/library/nginx:1.29"}`, "program_staff_only"},
		{"a command", `{"command":["sh"]}`, "program_staff_only"},
		{"the game entry", `{"reach":{"gameEntry":true}}`, "reach_staff_only"},
		{"a wider network", `{"reach":{"cidrs":["192.168.0.0/16"]}}`, "reach_staff_only"},
		{"a server of somebody else", `{"reach":{"servers":["theirs"]}}`, "reach_foreign_server"},
		{"a part of what was granted", `{"reach":{"cidrs":["192.168.0.10"]}}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newProgramFixture(granted)
			w := do(f.as("u1", "user"), "PATCH", "/api/v1/programs/tunnel", c.body, jsonHeader)
			_, patched := f.cluster.patched["tunnel"]
			if c.refusal == "" {
				if w.Code != http.StatusOK || !patched {
					t.Errorf("answered %d %s, want the change made", w.Code, w.Body)
				}
				return
			}
			if decodeErr(t, w) != c.refusal || patched {
				t.Errorf("answered %d %s (changed: %v), want %s", w.Code, w.Body, patched, c.refusal)
			}
		})
	}
	f := newProgramFixture(granted)
	if w := do(f.as("u2", "user"), "PATCH", "/api/v1/programs/tunnel", `{"reach":{}}`, jsonHeader); w.Code != http.StatusForbidden {
		t.Errorf("changing the program of somebody else answered %d %s", w.Code, w.Body)
	}
}

func TestTunnelsGiveNoReachTheCallerMayNotGrant(t *testing.T) {
	const form = `{"serverAddr":"frp.example.net","serverPort":7000,"revision":"","tunnels":[`
	game := form + `{"name":"game","protocol":"tcp","gameEntry":true,"remotePort":25565}]}`
	for _, c := range []struct {
		name, body, refusal string
		granted             v1alpha1.ProgramReach
		want                v1alpha1.ProgramReach
	}{
		{name: "the game entry", body: game, refusal: "reach_staff_only"},
		{name: "the game entry once granted", body: game, granted: v1alpha1.ProgramReach{GameEntry: true}, want: v1alpha1.ProgramReach{GameEntry: true}},
		{name: "a server of somebody else", body: form + `{"name":"map","protocol":"tcp","server":"theirs","port":8123,"remotePort":8123}]}`, refusal: "reach_foreign_server"},
		{name: "a private address", body: form + `{"name":"nas","protocol":"tcp","address":"192.168.1.10","port":80,"remotePort":80}]}`, refusal: "reach_staff_only"},
		{name: "an frp server at a private address", body: `{"serverAddr":"10.0.0.5","serverPort":7000,"revision":"","tunnels":[]}`, refusal: "reach_staff_only"},
		{name: "their own server, keeping what was granted", body: form + `{"name":"map","protocol":"tcp","server":"mine","port":8123,"remotePort":8123}]}`,
			granted: v1alpha1.ProgramReach{GameEntry: true, CIDRs: []string{"192.168.1.0/24"}},
			want:    v1alpha1.ProgramReach{GameEntry: true, Servers: []string{"mine"}, CIDRs: []string{"192.168.1.0/24"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newProgramFixture(c.granted)
			w := do(f.as("u1", "user"), "PUT", "/api/v1/programs/tunnel/frp", c.body, jsonHeader)
			if c.refusal != "" {
				if decodeErr(t, w) != c.refusal || f.files.writes != 0 {
					t.Errorf("answered %d %s after %d writes, want %s and none", w.Code, w.Body, f.files.writes, c.refusal)
				}
				return
			}
			if w.Code != http.StatusOK {
				t.Fatalf("answered %d %s", w.Code, w.Body)
			}
			reach := c.granted
			if patch, ok := f.cluster.patched["tunnel"]; ok {
				reach = patch.Program.Reach
			}
			if got, want := reachText(reach), reachText(c.want); got != want {
				t.Errorf("the program may connect to %s, want %s", got, want)
			}
		})
	}
}

func reachText(reach v1alpha1.ProgramReach) string {
	raw, _ := json.Marshal(reach)
	return string(raw)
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
	f := newProgramFixture(v1alpha1.ProgramReach{Servers: []string{"mine"}})
	f.files.files["frpc.toml"] = []byte(byHand)
	h := f.as("u1", "user")

	w := do(h, "GET", "/api/v1/programs/tunnel/frp", "", nil)
	if strings.Contains(w.Body.String(), "sesame") {
		t.Errorf("reading the tunnels gives the token away: %s", w.Body)
	}
	var read frpSettings
	if err := json.Unmarshal(w.Body.Bytes(), &read); err != nil || w.Code != http.StatusOK {
		t.Fatalf("reading answered %d %s", w.Code, w.Body)
	}
	body := `{"serverAddr":"new.example.net","serverPort":7000,"revision":"` + read.Revision + `","tunnels":[{"name":"map","protocol":"tcp","server":"mine","port":8100,"remotePort":8123}]}`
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
		"POST /api/v1/servers/{name}/access/whitelist", "PUT /api/v1/servers/{name}/access/whitelist", "GET /api/v1/servers/{name}/access/whitelist",
		"GET /api/v1/servers/{name}/access/sources", "GET /api/v1/servers/{name}/access/players", "POST /api/v1/servers/{name}/access/kick",
		"POST /api/v1/servers/{name}/access/ban", "GET /api/v1/servers/{name}/access/ban", "POST /api/v1/servers/{name}/access/permission",
		"POST /api/v1/servers/{name}/access/group", "GET /api/v1/servers/{name}/access/luckperms/{player}",
		"GET /api/v1/servers/{name}/allowlist", "PUT /api/v1/servers/{name}/allowlist/{uuid}", "GET /api/v1/servers/{name}/extensions",
		"GET /api/v1/servers/{name}/config/paper-global", "PATCH /api/v1/servers/{name}/config/paper-global",
		"POST /api/v1/internal/servers/{name}/ready", "POST /api/v1/internal/servers/{name}/join-event",
		"POST /api/v1/internal/servers/{name}/wake", "POST /api/v1/internal/servers/{name}/claim", "GET /api/v1/internal/servers/{name}/menu",
	}
	f := newProgramFixture(v1alpha1.ProgramReach{})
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
		target := strings.NewReplacer("{name}", "tunnel", "{player}", "Notch", "{uuid}", steveUUID, "{id}", "1", "{user_id}", "u9").Replace(rt.Pattern)
		w := do(h, rt.Method, target, `{}`, jsonHeader)
		if got, want := strings.Contains(w.Body.String(), `"not_for_programs"`), slices.Contains(refused, route); got != want {
			t.Errorf("%s on a program answered %d %s, refused as a game route: %v, want %v", route, w.Code, w.Body, got, want)
		}
	}
}
