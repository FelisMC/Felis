package api

import (
	"errors"
	"net/http"
	"regexp"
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
	"kick": true, "ban": true, "ban-ip": true, "pardon": true, "whitelist": true,
	"tp": true, "teleport": true, "spawnpoint": true, "gamemode": true, "kill": true, "clear": true,
	"effect": true, "experience": true, "xp": true, "tag": true,
	"advancement": true, "recipe": true, "enchant": true, "damage": true, "attribute": true, "ride": true,
}

// textCommands show formatted text, which can run a command for the player who clicks it.
var textCommands = map[string]bool{"tellraw": true, "title": true, "team": true, "scoreboard": true}

// itemCommands can hand out an item that holds a command, but only through item data in brackets.
var itemCommands = map[string]bool{"give": true, "item": true, "loot": true}

var (
	clickCommand = regexp.MustCompile(`(?i)run_command`)
	// escapedText can hide a command from a search for its name.
	escapedText = regexp.MustCompile(`(?i)\\(?:[ux]|n\{)`)
	// unfinishedText is completed by the game, so a search for a command's name can miss it.
	unfinishedText = regexp.MustCompile(`\\|\$\(`)
	// assembledData can put a command together from pieces stored by earlier lines.
	assembledData = regexp.MustCompile(`\bdata (?:(?:modify|merge) (?:block|storage)|modify entity .+ (?:set|merge|append|prepend|insert -?\d+) (?:from|string))\b`)
	// savingCommand would write the world, or change its saving, while a backup copies it.
	savingCommand = regexp.MustCompile(`(?i)\bsave-(?:all|off|on)\b`)
)

// inert reports whether the named command, given with its whole line, can neither run nor plant another command.
func inert(name, line string) bool {
	switch {
	case textCommands[name]:
		return !clickCommand.MatchString(line) && !escapedText.MatchString(line)
	case itemCommands[name]:
		return !strings.ContainsAny(line, "{[")
	case name == "data":
		return strings.HasPrefix(line[strings.IndexByte(line, ' ')+1:], "get ")
	default:
		return inertCommands[name]
	}
}

// prefixCommands only run the command after their run.
var prefixCommands = map[string]bool{"execute": true, "return": true}

// executeSubcommands can follow execute since Minecraft 1.13.
var executeSubcommands = map[string]bool{
	"align": true, "anchored": true, "as": true, "at": true, "facing": true, "if": true, "in": true,
	"on": true, "positioned": true, "rotated": true, "run": true, "store": true, "summon": true, "unless": true,
}

// oldExecute recognizes execute <entity> <x> <y> <z> <command> from before 1.13, also for a player named like a subcommand.
func oldExecute(fields []string) bool {
	if len(fields) < 2 || !executeSubcommands[fields[1]] {
		return true
	}
	if len(fields) < 6 || slices.ContainsFunc(fields[2:5], notCoordinate) {
		return false
	}
	return fields[5] == "summon" || !executeSubcommands[fields[5]]
}

func notCoordinate(field string) bool {
	return !strings.ContainsAny(field[:1], "~+-.0123456789")
}

// grantsPermissions checks the command after every run, because an earlier run may be the name of an objective or a tag.
func grantsPermissions(command string) bool {
	fields := strings.Fields(strings.ToLower(command))
	if len(fields) == 0 {
		return false
	}
	first := bareCommand(fields[0])
	if !prefixCommands[first] {
		return namesPermissionCommand(fields)
	}
	if first == "execute" && oldExecute(fields) {
		return holdsPermissionCommand(strings.Join(fields, " "))
	}
	for i, field := range fields {
		if field == "run" && namesPermissionCommand(fields[i+1:]) {
			return true
		}
	}
	return false
}

func namesPermissionCommand(fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	line := strings.Join(fields, " ")
	if first := bareCommand(fields[0]); prefixCommands[first] || inert(first, line) {
		return false
	}
	return holdsPermissionCommand(line)
}

// holdsPermissionCommand matches a permission command anywhere, because other commands run or store the ones passed to them.
func holdsPermissionCommand(line string) bool {
	if unfinishedText.MatchString(line) || assembledData.MatchString(line) {
		return true
	}
	words := strings.FieldsFunc(line, func(c rune) bool { return strings.ContainsRune(" ,[]{}", c) })
	return slices.ContainsFunc(words, func(word string) bool { return permissionCommands[bareCommand(word)] })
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
				"op, deop and LuckPerms commands need manage access to this server, and so do commands that can hide one: "+
					"changes to block or storage data, copied entity data, and text with backslashes"))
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
	if !serverHasProcess(*info) {
		writeError(w, r, newError(http.StatusConflict, "not_running",
			"start the server before sending console commands"))
		return
	}
	err = a.Cluster.CheckFileAccess(r.Context(), name)
	if !savingCommand.MatchString(command) {
		err = besidesBackup(err)
	}
	if err != nil {
		writeLookupError(w, r, maintenanceError(err, ""))
		return
	}
	// The platform carries out a bare restart command itself.
	if isBareCommand(command, "restart") {
		if a.restartServer(w, r, rec, a.Cluster.RestartServer) {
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
