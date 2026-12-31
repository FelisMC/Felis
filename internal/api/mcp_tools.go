package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"felis.lolicon.best/internal/fileedit"
)

const (
	maxListAnswer = 4 << 20
	// maxFileAnswer fits a file of the largest size in base64.
	maxFileAnswer = fileedit.MaxReadBytes*4/3 + 4<<10

	consoleLinesDefault = 100
	operationsShown     = 40
)

type toolKind int

const (
	toolReads toolKind = iota
	toolChanges
	toolDestroys
)

func newTool(kind toolKind, name, description string) *mcp.Tool {
	return &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{
		ReadOnlyHint: kind == toolReads, DestructiveHint: new(kind == toolDestroys), OpenWorldHint: new(false),
	}}
}

func addTool[In any](s *mcp.Server, t *mcp.Tool, run func(In) (*mcp.CallToolResult, error)) {
	mcp.AddTool(s, t, func(_ context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		result, err := run(in)
		return result, nil, err
	})
}

// addRoute adds a tool that is one call to a route.
func addRoute[In any](c *agentCall, s *mcp.Server, route string, t *mcp.Tool, call func(In) routeCall) {
	if !c.may(route) {
		return
	}
	addTool(s, t, func(in In) (*mcp.CallToolResult, error) {
		answer, err := c.do(route, call(in), maxToolAnswer)
		if err != nil {
			return nil, err
		}
		return toolResult(answer), nil
	})
}

func onServer(name string) map[string]string { return map[string]string{"name": name} }

func queryOf(pairs ...string) url.Values {
	q := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	return q
}

type noInput struct{}

type serverInput struct {
	Server string `json:"server" jsonschema:"name of the server as list_servers gives it"`
}

type pathInput struct {
	Server string `json:"server" jsonschema:"name of the server"`
	Path   string `json:"path" jsonschema:"path below the server's directory, such as server.properties or plugins/Essentials/config.yml"`
}

func (c *agentCall) addTools(s *mcp.Server) {
	c.addServerTools(s)
	c.addProgramTools(s)
	c.addConsoleTools(s)
	c.addFileTools(s)
	c.addPlayerTools(s)
	c.addBackupTools(s)
	c.addOperationTools(s)
}

func (c *agentCall) addServerTools(s *mcp.Server) {
	addRoute(c, s, "GET /api/v1/me", newTool(toolReads, "get_account", "Show whose key this is and what role they have."),
		func(noInput) routeCall { return routeCall{} })
	c.addListServers(s)
	addRoute(c, s, "GET /api/v1/servers/{name}/status",
		newTool(toolReads, "get_server", "Show the state, players, software, resources and settings of one server."),
		func(in serverInput) routeCall { return routeCall{path: onServer(in.Server)} })
	addRoute(c, s, "GET /api/v1/servers/{name}/usage",
		newTool(toolReads, "get_usage", "Show the processor, memory and disk use of one server."),
		func(in serverInput) routeCall { return routeCall{path: onServer(in.Server)} })

	addRoute(c, s, "POST /api/v1/servers/{name}/wake", newTool(toolChanges, "start_server", "Start a server. It is ready when get_server says so."),
		func(in serverInput) routeCall { return routeCall{path: onServer(in.Server)} })
	addRoute(c, s, "POST /api/v1/servers/{name}/stop", newTool(toolDestroys, "stop_server", "Save and stop a server. Players on it are disconnected."),
		func(in serverInput) routeCall { return routeCall{path: onServer(in.Server)} })
	type restartInput struct {
		Server string `json:"server" jsonschema:"name of the server"`
		Notice bool   `json:"notice,omitempty" jsonschema:"warn the players in the game and restart 30 seconds later"`
	}
	addRoute(c, s, "POST /api/v1/servers/{name}/restart", newTool(toolDestroys, "restart_server", "Restart a running server. Players on it are disconnected."),
		func(in restartInput) routeCall {
			return routeCall{path: onServer(in.Server), body: map[string]any{"notice": in.Notice}}
		})

	c.addCreateServer(s)
	type deleteInput struct {
		Server  string `json:"server" jsonschema:"name of the server"`
		Confirm string `json:"confirm" jsonschema:"the name of the server once more"`
		Remove  bool   `json:"remove,omitempty" jsonschema:"staff only: also remove the server itself and free its name; otherwise its world is archived and the server becomes free for others to claim"`
	}
	addRoute(c, s, "PUT /api/v1/servers/{name}/retirement",
		newTool(toolDestroys, "delete_server", "Give up or delete a server. It stops at once; its world is archived as a backup and removed within about 15 minutes. "+
			"Until then DELETE /api/v1/servers/{name}/retirement with run_operation cancels it."),
		func(in deleteInput) routeCall {
			return routeCall{path: onServer(in.Server), body: map[string]any{"confirm": in.Confirm, "delete": in.Remove}}
		})
}

// serverRow is what list_servers shows of a server.
type serverRow struct {
	Name          string       `json:"name"`
	DisplayName   string       `json:"displayName,omitempty"`
	Subdomain     string       `json:"subdomain,omitempty"`
	Phase         string       `json:"phase,omitempty"`
	DesiredState  string       `json:"desiredState,omitempty"`
	PlayersOnline int32        `json:"playersOnline"`
	PlayersMax    int32        `json:"playersMax"`
	Owner         string       `json:"owner,omitempty"`
	Owned         bool         `json:"owned"`
	Claimable     bool         `json:"claimable,omitempty"`
	AccessRole    string       `json:"accessRole,omitempty"`
	System        bool         `json:"system,omitempty"`
	Protected     bool         `json:"protected,omitempty"`
	DiskFull      bool         `json:"diskFull,omitempty"`
	StartGaveUp   bool         `json:"startGaveUp,omitempty"`
	Tags          []string     `json:"tags,omitempty"`
	Retiring      *RetireState `json:"retiring,omitempty"`
}

func (s serverRow) matches(text string) bool {
	return slices.ContainsFunc(append([]string{s.Name, s.DisplayName, s.Subdomain, s.Owner}, s.Tags...), func(field string) bool {
		return strings.Contains(strings.ToLower(field), strings.ToLower(text))
	})
}

func (c *agentCall) addListServers(s *mcp.Server) {
	route := "GET /api/v1/me/servers"
	if c.may("GET /api/v1/fleet") {
		route = "GET /api/v1/fleet"
	}
	if !c.may(route) {
		return
	}
	type listInput struct {
		Search string `json:"search,omitempty" jsonschema:"only servers with this text in their name, address, owner or tags"`
	}
	addTool(s, newTool(toolReads, "list_servers", "List the servers this key reaches, with their state and players."), func(in listInput) (*mcp.CallToolResult, error) {
		var found struct {
			Servers []serverRow `json:"servers"`
		}
		if refused, err := c.read(route, routeCall{}, maxListAnswer, &found); refused != nil || err != nil {
			return refused, err
		}
		found.Servers = slices.DeleteFunc(found.Servers, func(s serverRow) bool { return !s.matches(in.Search) })
		return jsonResult(found)
	})
}

func jsonResult(v any) (*mcp.CallToolResult, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	text := string(raw)
	if len(text) > maxToolAnswer {
		text = text[:maxToolAnswer] + "\n\n[The answer goes on and was cut here. Narrow the search.]"
	}
	return textResult(text), nil
}

func (c *agentCall) addCreateServer(s *mcp.Server) {
	const own, staff = "POST /api/v1/me/servers", "POST /api/v1/servers"
	type createInput struct {
		Name       string `json:"name" jsonschema:"identifier: lower-case letters, digits and hyphens; it cannot change later"`
		Display    string `json:"display_name,omitempty" jsonschema:"name that people see"`
		Subdomain  string `json:"subdomain,omitempty" jsonschema:"first part of the address players enter; the same as name when left out"`
		Software   string `json:"software" jsonschema:"paper, purpur, fabric, quilt, forge, neoforge or vanilla"`
		Version    string `json:"minecraft_version" jsonschema:"such as 1.21.11; GET /api/v1/software/{type}/versions lists them"`
		Build      string `json:"build,omitempty" jsonschema:"build of the software; the recommended one when left out"`
		Memory     string `json:"memory" jsonschema:"such as 4Gi"`
		Storage    string `json:"storage" jsonschema:"disk space, such as 10Gi"`
		AcceptEULA bool   `json:"accept_eula" jsonschema:"true only if the person has said that they accept the Minecraft EULA (https://aka.ms/MinecraftEULA)"`
		Seed       string `json:"seed,omitempty" jsonschema:"world seed"`
		OwnerID    string `json:"owner_id,omitempty" jsonschema:"staff only: account ID that gets the server; the key's owner when left out"`
	}
	route := own
	if c.may(staff) {
		route = staff
	}
	addRoute(c, s, route, newTool(toolChanges, "create_server", "Create a server. GET /api/v1/me/server-quota says how much its owner may still use."),
		func(in createInput) routeCall {
			software := map[string]any{"type": in.Software, "minecraftVersion": in.Version, "build": in.Build}
			body := map[string]any{
				"name": in.Name, "displayName": in.Display, "subdomain": in.Subdomain, "software": software,
				"memory": in.Memory, "storage": in.Storage, "acceptEula": in.AcceptEULA, "seed": in.Seed,
			}
			if in.Subdomain == "" {
				body["subdomain"] = in.Name
			}
			switch {
			case in.OwnerID != "":
				body["ownerId"] = in.OwnerID
			case route == staff:
				body["ownerId"] = c.p.UserID
			}
			return routeCall{body: body}
		})
}

func (c *agentCall) addConsoleTools(s *mcp.Server) {
	const recent, stored = "GET /api/v1/servers/{name}/console/recent", "GET /api/v1/servers/{name}/console/history"
	type consoleInput struct {
		Server string `json:"server" jsonschema:"name of the server"`
		Lines  int    `json:"lines,omitempty" jsonschema:"how many of the newest lines to read, at most 2000; 100 when left out"`
	}
	if c.may(recent) {
		addTool(s, newTool(toolReads, "read_console", "Read the newest console lines of a server, or the end of its stored log while it is stopped."),
			func(in consoleInput) (*mcp.CallToolResult, error) {
				if in.Lines == 0 {
					in.Lines = consoleLinesDefault
				}
				answer, err := c.do(recent, routeCall{path: onServer(in.Server), query: queryOf("lines", strconv.Itoa(in.Lines))}, maxListAnswer)
				if err != nil {
					return nil, err
				}
				if answer.errorCode() == "not_running" {
					return c.readStoredLog(stored, in.Server, in.Lines)
				}
				var page struct {
					Lines []string `json:"lines"`
				}
				if !answer.ok() || json.Unmarshal(answer.body.Bytes(), &page) != nil {
					return toolResult(answer), nil
				}
				return textResult(lastLines(page.Lines, in.Lines)), nil
			})
	}
	type commandInput struct {
		Server  string `json:"server" jsonschema:"name of the server"`
		Command string `json:"command" jsonschema:"one console command without the leading slash"`
	}
	addRoute(c, s, "POST /api/v1/servers/{name}/command",
		newTool(toolDestroys, "run_command", "Run one command in the console of a running server and return its output. Some commands answer only in the console; read_console shows that."),
		func(in commandInput) routeCall {
			return routeCall{path: onServer(in.Server), body: map[string]any{"command": in.Command}}
		})
}

func (c *agentCall) readStoredLog(route, server string, lines int) (*mcp.CallToolResult, error) {
	var page fileedit.LogTailPage
	if refused, err := c.read(route, routeCall{path: onServer(server)}, maxListAnswer, &page); refused != nil || err != nil {
		return refused, err
	}
	text := strings.TrimRight(string(page.Content), "\r\n")
	return textResult("[The server is stopped; this is the end of its stored log.]\n" + lastLines(strings.Split(text, "\n"), lines)), nil
}

var terminalCodes = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// lastLines joins the newest lines that fit into one answer.
func lastLines(lines []string, count int) string {
	lines = lines[max(0, len(lines)-count):]
	text := terminalCodes.ReplaceAllString(strings.Join(lines, "\n"), "")
	if len(text) <= maxToolAnswer {
		return text
	}
	text = text[len(text)-maxToolAnswer:]
	_, text, _ = strings.Cut(text, "\n")
	return "[Older lines were cut.]\n" + text
}

func (c *agentCall) addFileTools(s *mcp.Server) {
	const read, write = "GET /api/v1/servers/{name}/file", "PUT /api/v1/servers/{name}/file"
	type listInput struct {
		Server string `json:"server" jsonschema:"name of the server"`
		Path   string `json:"path,omitempty" jsonschema:"directory below the server's directory; the top when left out"`
	}
	addRoute(c, s, "GET /api/v1/servers/{name}/files", newTool(toolReads, "list_files", "List a directory of a server."),
		func(in listInput) routeCall {
			return routeCall{path: onServer(in.Server), query: queryOf("path", in.Path)}
		})
	type searchInput struct {
		Server string `json:"server" jsonschema:"name of the server"`
		Text   string `json:"text" jsonschema:"part of the file name"`
		Path   string `json:"path,omitempty" jsonschema:"directory to search below; the whole server when left out"`
	}
	addRoute(c, s, "GET /api/v1/servers/{name}/files/search", newTool(toolReads, "search_files", "Find files of a server by a part of their name."),
		func(in searchInput) routeCall {
			return routeCall{path: onServer(in.Server), query: queryOf("path", in.Path, "q", in.Text)}
		})
	if c.may(read) {
		type readInput struct {
			pathInput
			StartLine int `json:"start_line,omitempty" jsonschema:"first line to show, counted from 1"`
			Lines     int `json:"lines,omitempty" jsonschema:"how many lines to show; as many as fit when left out"`
		}
		addTool(s, newTool(toolReads, "read_file", "Read a text file of a server. Passwords the platform manages show as <redacted by felis>; leave them so when editing."),
			func(in readInput) (*mcp.CallToolResult, error) {
				file, refused, err := c.readFile(read, in.pathInput)
				if refused != nil || err != nil {
					return refused, err
				}
				return file.show(in.StartLine, in.Lines)
			})
	}
	if c.may(read) && c.may(write) {
		type writeInput struct {
			pathInput
			Content      string `json:"content" jsonschema:"the whole new text of the file"`
			ExpectSHA256 string `json:"expect_sha256,omitempty" jsonschema:"the sha256 that read_file gave, to replace an existing file; leave it out to create a new one"`
		}
		addTool(s, newTool(toolDestroys, "write_file", "Create a text file or replace all of one. Its folder has to exist; POST /api/v1/servers/{name}/files/mkdir makes one. Most software reads its configuration only when it starts."),
			func(in writeInput) (*mcp.CallToolResult, error) {
				return c.writeFile(write, in.pathInput, in.Content, in.ExpectSHA256)
			})
		type editInput struct {
			pathInput
			OldText string `json:"old_text" jsonschema:"text that occurs exactly once in the file"`
			NewText string `json:"new_text" jsonschema:"text that takes its place"`
		}
		addTool(s, newTool(toolDestroys, "edit_file", "Replace one passage of a text file. Most software reads its configuration only when it starts."),
			func(in editInput) (*mcp.CallToolResult, error) {
				file, refused, err := c.readFile(read, in.pathInput)
				if refused != nil || err != nil {
					return refused, err
				}
				if n := strings.Count(file.text, in.OldText); in.OldText == "" || n != 1 {
					return nil, fmt.Errorf("old_text must occur exactly once in the file; it occurs %d times", n)
				}
				return c.writeFile(write, in.pathInput, strings.Replace(file.text, in.OldText, in.NewText, 1), file.sha256)
			})
	}
	addRoute(c, s, "DELETE /api/v1/servers/{name}/file", newTool(toolDestroys, "delete_file", "Delete a file or a whole directory of a server for good."),
		func(in pathInput) routeCall {
			return routeCall{path: onServer(in.Server), query: queryOf("path", in.Path)}
		})
}

type agentFile struct {
	path, text, sha256 string
}

func (c *agentCall) readFile(route string, in pathInput) (*agentFile, *mcp.CallToolResult, error) {
	var body struct {
		Content []byte `json:"content"`
		SHA256  string `json:"sha256"`
	}
	refused, err := c.read(route, routeCall{path: onServer(in.Server), query: queryOf("path", in.Path)}, maxFileAnswer, &body)
	if refused != nil || err != nil {
		return nil, refused, err
	}
	if !utf8.Valid(body.Content) {
		return nil, nil, errors.New("this is not a text file in UTF-8")
	}
	return &agentFile{path: in.Path, text: string(body.Content), sha256: body.SHA256}, nil, nil
}

// show gives the facts and the text of the file apart, so that the text cannot pass for facts.
func (f *agentFile) show(start, count int) (*mcp.CallToolResult, error) {
	lines := strings.SplitAfter(f.text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	start = max(start, 1)
	if start > 1 && start > len(lines) {
		return nil, fmt.Errorf("the file has only %d lines", len(lines))
	}
	var shown strings.Builder
	end := start - 1
	for _, line := range lines[start-1:] {
		if count > 0 && end-start+1 >= count || shown.Len()+len(line) > maxToolAnswer {
			break
		}
		shown.WriteString(line)
		end++
	}
	if end < start && len(lines) > 0 {
		return nil, fmt.Errorf("line %d is too long to show", start)
	}
	facts, err := json.Marshal(map[string]any{
		"path": f.path, "sha256": f.sha256, "total_lines": len(lines), "first_line": start, "last_line": end,
	})
	if err != nil {
		return nil, err
	}
	return textResult(string(facts), shown.String()), nil
}

func (c *agentCall) writeFile(route string, in pathInput, text, expect string) (*mcp.CallToolResult, error) {
	sum := sha256.Sum256([]byte(text))
	body := map[string]any{"content": []byte(text), "content_sha256": hex.EncodeToString(sum[:])}
	if expect == "" {
		body["create_only"] = true
	} else {
		body["expect_sha256"] = expect
	}
	answer, err := c.do(route, routeCall{path: onServer(in.Server), query: queryOf("path", in.Path), body: body}, maxToolAnswer)
	if err != nil {
		return nil, err
	}
	return toolResult(answer), nil
}

func (c *agentCall) addPlayerTools(s *mcp.Server) {
	addRoute(c, s, "GET /api/v1/servers/{name}/access/players", newTool(toolReads, "list_players", "List the players on a running server."),
		func(in serverInput) routeCall { return routeCall{path: onServer(in.Server)} })
	addRoute(c, s, "GET /api/v1/servers/{name}/access/whitelist", newTool(toolReads, "get_whitelist", "Show whether the whitelist of a server is on and who is on it."),
		func(in serverInput) routeCall { return routeCall{path: onServer(in.Server)} })
	addRoute(c, s, "GET /api/v1/servers/{name}/access/ban", newTool(toolReads, "get_bans", "List the banned players of a server."),
		func(in serverInput) routeCall { return routeCall{path: onServer(in.Server)} })

	type playerListInput struct {
		Server string `json:"server" jsonschema:"name of the server"`
		Action string `json:"action" jsonschema:"add or remove for the whitelist, ban or pardon for bans"`
		Player string `json:"player,omitempty" jsonschema:"player name, to add or ban; needs joined or source as well"`
		Joined bool   `json:"joined,omitempty" jsonschema:"look the name up among the players who have joined this server"`
		Source string `json:"source,omitempty" jsonschema:"otherwise the tag of the sign-in service to look the name up at; GET /api/v1/servers/{name}/access/sources lists them"`
		UUID   string `json:"uuid,omitempty" jsonschema:"player UUID from the list, to remove or pardon"`
	}
	change := func(in playerListInput) routeCall {
		return routeCall{path: onServer(in.Server), body: accessListRequest{
			Action: accessAction(in.Action), Player: in.Player, Joined: in.Joined, Source: in.Source, UUID: in.UUID,
		}}
	}
	addRoute(c, s, "POST /api/v1/servers/{name}/access/whitelist",
		newTool(toolChanges, "change_whitelist", "Add a player to the whitelist of a server or remove one."), change)
	addRoute(c, s, "POST /api/v1/servers/{name}/access/ban", newTool(toolChanges, "change_bans", "Ban a player from a server or pardon one."), change)
	type kickInput struct {
		Server string `json:"server" jsonschema:"name of the server"`
		Player string `json:"player" jsonschema:"name of a player who is on the server"`
	}
	addRoute(c, s, "POST /api/v1/servers/{name}/access/kick", newTool(toolChanges, "kick_player", "Disconnect a player from a running server."),
		func(in kickInput) routeCall {
			return routeCall{path: onServer(in.Server), body: map[string]any{"player": in.Player}}
		})
}

func (c *agentCall) addBackupTools(s *mcp.Server) {
	type listInput struct {
		Server string `json:"server,omitempty" jsonschema:"only backups of this server"`
		Limit  int    `json:"limit,omitempty" jsonschema:"how many to show; 50 when left out"`
		Offset int    `json:"offset,omitempty" jsonschema:"how many of the newest to skip"`
	}
	addRoute(c, s, "GET /api/v1/backups", newTool(toolReads, "list_backups", "List world backups, newest first."),
		func(in listInput) routeCall {
			if in.Limit <= 0 {
				in.Limit = 50
			}
			return routeCall{query: queryOf("server", in.Server, "limit", strconv.Itoa(in.Limit), "offset", strconv.Itoa(in.Offset))}
		})
	addRoute(c, s, "POST /api/v1/servers/{name}/backup", newTool(toolChanges, "create_backup", "Back up the files of a server now."),
		func(in serverInput) routeCall { return routeCall{path: onServer(in.Server)} })

	type restoreInput struct {
		Server   string `json:"server" jsonschema:"name of the server; it has to be stopped"`
		BackupID string `json:"backup_id" jsonschema:"ID from list_backups"`
		KeepNow  *bool  `json:"keep_present_world,omitempty" jsonschema:"back up the present files first, so that this can be undone; true when left out"`
	}
	addRoute(c, s, "POST /api/v1/servers/{name}/restore-backup",
		newTool(toolDestroys, "restore_backup", "Replace the files of a stopped server with those of a backup."),
		func(in restoreInput) routeCall {
			return routeCall{path: onServer(in.Server), body: map[string]any{
				"backup_id": in.BackupID, "safety_snapshot": in.KeepNow == nil || *in.KeepNow,
			}}
		})
	type deleteInput struct {
		BackupID string `json:"backup_id" jsonschema:"ID from list_backups"`
	}
	addRoute(c, s, "DELETE /api/v1/backups/{id}", newTool(toolDestroys, "delete_backup", "Delete a backup for good."),
		func(in deleteInput) routeCall { return routeCall{path: map[string]string{"id": in.BackupID}} })
}

type operationInput struct {
	Operation string         `json:"operation" jsonschema:"method and path as find_operations gives them, such as GET /api/v1/servers/{name}/jobs"`
	Path      map[string]any `json:"path,omitempty" jsonschema:"a value for every name in braces in the path"`
	Query     map[string]any `json:"query,omitempty" jsonschema:"query parameters"`
}

type changeInput struct {
	operationInput
	Body map[string]any `json:"body,omitempty" jsonschema:"request body as describe_operation gives it"`
}

func (c *agentCall) addOperationTools(s *mcp.Server) {
	addRoute(c, s, "GET /api/v1/account/approvals", newTool(toolReads, "list_approvals", "List the requests of this key that its owner had to approve."),
		func(noInput) routeCall { return routeCall{} })
	type approvalInput struct {
		ID string `json:"id" jsonschema:"ID from an approval_required answer"`
	}
	addRoute(c, s, "GET /api/v1/account/approvals/{id}", newTool(toolReads, "get_approval", "Show whether a request has been approved and how it went."),
		func(in approvalInput) routeCall { return routeCall{path: map[string]string{"id": in.ID}} })

	type findInput struct {
		Words string `json:"words,omitempty" jsonschema:"English words that all have to occur, such as schedule or player blacklist"`
	}
	addTool(s, newTool(toolReads, "find_operations", "Search everything else that this key can do on the platform."), func(in findInput) (*mcp.CallToolResult, error) {
		return jsonResult(c.findOperations(in.Words))
	})
	type describeInput struct {
		Operation string `json:"operation" jsonschema:"method and path as find_operations gives them"`
	}
	addTool(s, newTool(toolReads, "describe_operation", "Show the parameters and the request body of an operation."), func(in describeInput) (*mcp.CallToolResult, error) {
		op, err := c.operation(in.Operation)
		if err != nil {
			return nil, err
		}
		return jsonResult(struct {
			operationSummary
			operation
		}{summarize(op), op})
	})
	addTool(s, newTool(toolReads, "read_operation", "Run an operation that only reads."), func(in operationInput) (*mcp.CallToolResult, error) {
		if need, _ := keyScopeFor(in.Operation); need != KeyRead {
			return nil, fmt.Errorf("%s changes something; use run_operation", in.Operation)
		}
		return c.runOperation(in, nil)
	})
	if c.p.KeyScope.covers(KeyOperate) {
		addTool(s, newTool(toolDestroys, "run_operation", "Run any operation that this key may use."), func(in changeInput) (*mcp.CallToolResult, error) {
			return c.runOperation(in.operationInput, in.Body)
		})
	}
}

type operationSummary struct {
	Operation string   `json:"operation"`
	Summary   string   `json:"summary"`
	Access    KeyScope `json:"access"`
	Approval  string   `json:"approval,omitempty"`
}

func summarize(op operation) operationSummary {
	need, _ := keyScopeFor(op.Route)
	out := operationSummary{Operation: op.Route, Summary: op.Summary, Access: need}
	switch {
	case approvedKeyRoutes[op.Route]:
		out.Approval = "always"
	case partlyApprovedKeyRoutes[op.Route] != nil:
		out.Approval = "sometimes"
	}
	return out
}

func (c *agentCall) findOperations(words string) any {
	wanted := strings.Fields(strings.ToLower(words))
	found, total := []operationSummary{}, 0
	for _, op := range c.e.operations {
		if !c.may(op.Route) || slices.ContainsFunc(wanted, func(word string) bool { return !strings.Contains(op.words, word) }) {
			continue
		}
		if total++; total <= operationsShown {
			found = append(found, summarize(op))
		}
	}
	return map[string]any{"operations": found, "total": total}
}

func (c *agentCall) operation(route string) (operation, error) {
	i := slices.IndexFunc(c.e.operations, func(op operation) bool { return op.Route == route })
	if i < 0 || !c.may(route) {
		return operation{}, fmt.Errorf("this key has no operation %q; find_operations lists the ones it has", route)
	}
	return c.e.operations[i], nil
}

func (c *agentCall) runOperation(in operationInput, body map[string]any) (*mcp.CallToolResult, error) {
	op, err := c.operation(in.Operation)
	if err != nil {
		return nil, err
	}
	query, err := queryValues(in.Query)
	if err != nil {
		return nil, err
	}
	names, err := queryValues(in.Path)
	if err != nil {
		return nil, err
	}
	call := routeCall{path: map[string]string{}, query: query}
	for name := range names {
		call.path[name] = names.Get(name)
	}
	if body != nil {
		call.body = body
	}
	answer, err := c.do(op.Route, call, maxToolAnswer)
	if err != nil {
		return nil, err
	}
	return toolResult(answer), nil
}
