package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// handlerTransport is a connection to a handler for a client that sends key.
type handlerTransport struct {
	h   http.Handler
	key string
}

func (c handlerTransport) RoundTrip(out *http.Request) (*http.Response, error) {
	in := httptest.NewRequest(out.Method, out.URL.String(), out.Body)
	in.Header = out.Header.Clone()
	in.Header.Set("Authorization", "Bearer "+c.key)
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, in)
	return w.Result(), nil
}

func (f *tokenFixture) mcpClient(t *testing.T, host, key string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: "https://" + host + "/mcp", MaxRetries: -1,
		HTTPClient: &http.Client{Transport: handlerTransport{f.api.ExternalHandler(), key}},
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

// callTool returns the text of an answer and whether the call was refused.
func callTool(session *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return err.Error(), true
	}
	var texts []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			texts = append(texts, text.Text)
		}
	}
	return strings.Join(texts, "\n"), result.IsError
}

func TestMCPOffersOnlyWhatTheKeyMayDo(t *testing.T) {
	looks := []string{"list_servers", "get_server", "read_console", "list_files", "read_file", "list_backups", "read_operation"}
	runs := []string{"start_server", "stop_server", "restart_server", "run_command", "write_file", "edit_file", "delete_file", "change_whitelist", "change_bans", "kick_player", "create_backup", "run_operation"}
	destroys := []string{"create_server", "delete_server", "restore_backup", "delete_backup"}
	for _, c := range []struct {
		scope      string
		has, lacks []string
	}{
		{"read", looks, slices.Concat(runs, destroys)},
		{"operate", slices.Concat(looks, runs), destroys},
		{"full", slices.Concat(looks, runs, destroys), nil},
	} {
		t.Run(c.scope, func(t *testing.T) {
			f := newTokenFixture(t)
			f.repo.passkeyCreds["owner-key"] = PasskeyCredential{ID: "owner-key", UserID: "owner1", Domain: testPasskeyDomain, UserVerified: true}
			key, _ := f.ownerKey(t, c.scope)
			session := f.mcpClient(t, tokenOpHost, key)
			listed, err := session.ListTools(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, tool := range listed.Tools {
				names = append(names, tool.Name)
			}
			for _, name := range c.has {
				if !slices.Contains(names, name) {
					t.Errorf("no tool %s", name)
				}
			}
			for _, name := range c.lacks {
				if slices.Contains(names, name) {
					t.Errorf("tool %s is offered", name)
				}
				if text, refused := callTool(session, name, map[string]any{"server": "survival", "confirm": "survival", "backup_id": "b1", "operation": "POST /api/v1/servers/{name}/stop"}); !refused {
					t.Errorf("tool %s ran: %s", name, text)
				}
			}
		})
	}
}

func TestMCPOperationsStayWithinTheKey(t *testing.T) {
	f := newTokenFixture(t)
	f.repo.passkeyCreds["owner-key"] = PasskeyCredential{ID: "owner-key", UserID: "owner1", Domain: testPasskeyDomain, UserVerified: true}
	sessions := map[string]*mcp.ClientSession{}
	for _, scope := range []string{"read", "operate", "full"} {
		key, _ := f.ownerKey(t, scope)
		sessions[scope] = f.mcpClient(t, tokenOpHost, key)
	}
	player, _ := f.create(t, tokenPlayerHost, "player-session", f.keyBody("ci"))
	sessions["player"] = f.mcpClient(t, tokenPlayerHost, player)

	survival := map[string]any{"name": "survival"}
	for _, c := range []struct {
		key, tool, operation string
		path                 map[string]any
	}{
		{"read", "read_operation", "POST /api/v1/servers/{name}/stop", survival},
		{"operate", "run_operation", "DELETE /api/v1/backups/{id}", map[string]any{"id": "b1"}},
		{"operate", "run_operation", "PUT /api/v1/servers/{name}/retirement", survival},
		{"full", "run_operation", "POST /api/v1/account/api-tokens", nil},
		{"full", "run_operation", "POST /api/v1/account/passkey/register/begin", nil},
		{"full", "run_operation", "PUT /api/v1/settings/api-tokens", nil},
		{"full", "run_operation", "POST /api/v1/account/approvals/{id}/approve", map[string]any{"id": "a1"}},
		{"full", "run_operation", "POST /mcp", nil},
		{"full", "run_operation", "GET /api/v1/internal/servers", nil},
		{"full", "read_operation", "DELETE /api/v1/settings/branding/logo", nil},
		{"full", "read_operation", "GET /api/v1/servers/{name}/status", map[string]any{"name": ".."}},
		{"full", "read_operation", "GET /api/v1/servers/{name}/status", map[string]any{"name": "survival", "extra": "1"}},
		{"player", "read_operation", "GET /api/v1/fleet", nil},
		{"player", "run_operation", "POST /api/v1/users", nil},
	} {
		args := map[string]any{"operation": c.operation}
		if c.path != nil {
			args["path"] = c.path
		}
		if text, refused := callTool(sessions[c.key], c.tool, args); !refused || strings.Contains(text, "approval_required") {
			t.Errorf("%s of %s with a %s key was not refused: %s", c.tool, c.operation, c.key, text)
		}
	}
	if text, refused := callTool(sessions["read"], "read_operation", map[string]any{"operation": "GET /api/v1/me"}); refused {
		t.Fatalf("reading the own account was refused: %s", text)
	}
}

func TestMCPTakesOnlyKeys(t *testing.T) {
	f := newTokenFixture(t)
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	accept := "application/json, text/event-stream"
	for _, origin := range []string{"https://" + tokenPlayerHost, "https://evil.example.net"} {
		w := do(f.api.ExternalHandler(), "POST", "https://"+tokenPlayerHost+"/mcp", call, map[string]string{
			"Cookie": sessionCookieName + "=player-session", "Content-Type": "application/json", "Accept": accept, "Origin": origin,
		})
		if w.Code != http.StatusUnauthorized {
			t.Errorf("a browser session of a page at %s = %d %s, want 401", origin, w.Code, w.Body.String())
		}
	}
	w := do(f.api.ExternalHandler(), "POST", "https://"+tokenPlayerHost+"/mcp", call, map[string]string{"Content-Type": "application/json", "Accept": accept})
	if want := `Bearer resource_metadata="https://` + tokenPlayerHost + `/.well-known/oauth-protected-resource/mcp"`; w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != want {
		t.Errorf("no key at /mcp = %d, WWW-Authenticate %q, want 401 and %q", w.Code, w.Header().Get("WWW-Authenticate"), want)
	}

	key, _ := f.create(t, tokenPlayerHost, "player-session", f.keyBody("ci"))
	if w := f.withKey("POST", tokenPlayerHost, "/mcp", "["+call+","+call+"]", key, "Accept", accept); w.Code != http.StatusBadRequest {
		t.Errorf("a batch = %d %s, want 400", w.Code, w.Body.String())
	}
	if w := f.withKey("POST", tokenPlayerHost, "/mcp", call, key, "Accept", accept); w.Code != http.StatusOK {
		t.Errorf("one call with a key = %d %s", w.Code, w.Body.String())
	}
}
