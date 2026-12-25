package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"
)

// maxConsoleCommandLen stays below the RCON packet limit including framing.
const maxConsoleCommandLen = 1024

type commandRequest struct {
	Command string `json:"command"`
	// Console types the line into the server console so its output lands in the log; RCON is only the fallback.
	Console bool `json:"console,omitempty"`
}

var permissionCommands = map[string]bool{
	"op": true, "deop": true,
	"lp": true, "lpb": true, "lpv": true, "luckperms": true, "luckpermsbungee": true, "luckpermsvelocity": true,
	"perm": true, "perms": true, "permission": true, "permissions": true, "pex": true, "permissionsex": true,
}

// inertCommands never run their arguments, so a permission command named in one is only a word or a player's name.
var inertCommands = map[string]bool{
	"say": true, "me": true, "tell": true, "msg": true, "w": true, "teammsg": true, "tm": true,
	"tellraw": true, "title": true, "kick": true, "ban": true, "ban-ip": true, "pardon": true, "whitelist": true,
	"tp": true, "teleport": true, "spawnpoint": true, "gamemode": true, "kill": true, "clear": true,
	"effect": true, "experience": true, "xp": true, "tag": true, "team": true, "scoreboard": true,
	"advancement": true, "recipe": true,
}

// grantsPermissions matches a permission command anywhere in the line, because other commands run the ones passed to them.
func grantsPermissions(command string) bool {
	fields := strings.Fields(strings.ToLower(command))
	if len(fields) == 0 {
		return false
	}
	first := bareCommand(fields[0])
	if inertCommands[first] {
		return false
	}
	if first == "execute" || first == "return" {
		fields = beforeInertRun(fields)
	}
	return slices.ContainsFunc(fields, func(f string) bool { return permissionCommands[bareCommand(f)] })
}

// beforeInertRun drops an inert command after the last run; an earlier run may be the name of an objective or a tag.
func beforeInertRun(fields []string) []string {
	for i := len(fields) - 2; i > 0; i-- {
		if fields[i] != "run" {
			continue
		}
		if inertCommands[bareCommand(fields[i+1])] {
			return fields[:i]
		}
		return fields
	}
	return fields
}

func bareCommand(token string) string {
	return strings.Trim(token[strings.LastIndexByte(token, ':')+1:], `/"'`)
}

func isBareCommand(command, want string) bool {
	fields := strings.Fields(strings.ToLower(command))
	return len(fields) == 1 && bareCommand(fields[0]) == want
}

func (a *API) handleCommand(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := validateManagedServerName(r, name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}

	var body commandRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}

	command, err := normalizeConsoleCommand(body.Command)
	if err != nil {
		writeError(w, r, err)
		return
	}

	rec, _, ok := a.authorizeServerName(w, r, name, ActionOperate)
	if !ok {
		return
	}
	if grantsPermissions(command) {
		allowed, _, err := a.checkServerAccess(r.Context(), principalFromContext(r.Context()), name, rec, ActionManage)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if !allowed {
			writeError(w, r, newError(http.StatusForbidden, "permission_command_needs_manager",
				"op, deop and LuckPerms commands need manage access to this server"))
			return
		}
	}
	if isBareCommand(command, "stop") {
		if a.stopServer(w, r, name) {
			writeJSON(w, http.StatusOK, ConsoleCommandResult{Name: name, Transport: "platform"})
		}
		return
	}

	// The transport repeats this check under its per-server lock.
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	if !serverAcceptsConsole(*info) {
		writeError(w, r, newError(http.StatusConflict, "not_running",
			"start the server before sending console commands"))
		return
	}
	if err := a.Cluster.CheckFileAccess(r.Context(), name); err != nil {
		writeLookupError(w, r, maintenanceError(err, ""))
		return
	}
	// The platform carries out a bare restart command itself.
	if isBareCommand(command, "restart") {
		if a.restartServer(w, r, rec) {
			writeJSON(w, http.StatusOK, ConsoleCommandResult{Name: name, Transport: "platform"})
		}
		return
	}

	if a.Console == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "console_unavailable",
			"console subsystem is not configured"))
		return
	}

	result, err := a.Console.SubmitCommand(r.Context(), name, command, body.Console)
	switch {
	case errors.Is(err, ErrConsoleOutcomeUnknown):
		a.audit(r, "console.command.uncertain", name)
		writeError(w, r, newError(http.StatusBadGateway, "command_outcome_unknown",
			"the command may already have executed; check the console log before sending it again"))
		return
	case errors.Is(err, ErrConsoleNotRunning):
		writeError(w, r, newError(http.StatusConflict, "not_running", "the server stopped accepting console input"))
		return
	case errors.Is(err, ErrConsoleUnavailable):
		writeError(w, r, newError(http.StatusServiceUnavailable, "console_unavailable",
			"no writable game console is available; wait for startup or restart the server after updating"))
		return
	case err != nil:
		writeLookupError(w, r, err)
		return
	}

	a.audit(r, "console.command", name)
	writeJSON(w, http.StatusOK, result)
}
