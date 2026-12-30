package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/rcon"
)

// Access state belongs to Minecraft and LuckPerms; validate every structured field before assembling RCON commands.
var (
	// mcNameRe restricts usernames to one RCON command token.
	mcNameRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)
	// lpNodeRe excludes separators and context syntax to prevent extra RCON arguments.
	lpNodeRe  = regexp.MustCompile(`^[A-Za-z0-9_.*+:/-]{1,200}$`)
	lpGroupRe = regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,36}$`)
	lpWorldRe = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,64}$`)
)

var (
	errInvalidPlayer = newError(http.StatusBadRequest, "bad_request",
		"invalid player name (1–16 chars: letters, digits, underscore)")
	errInvalidAction = newError(http.StatusBadRequest, "bad_request", "unknown action")
	errInvalidNode   = newError(http.StatusBadRequest, "bad_request",
		"invalid permission node (1–200 chars: letters, digits, . _ - * + : /)")
	errInvalidWorld = newError(http.StatusBadRequest, "bad_request",
		"invalid world (1–64 chars: letters, digits, . _ - : /)")
	errInvalidGroup = newError(http.StatusBadRequest, "bad_request",
		"invalid group (1–36 chars: letters, digits, . _ + -)")
	errConsoleNotConfigured = newError(http.StatusServiceUnavailable, "console_unavailable",
		"console subsystem is not configured")
)

// authorizeAccessCommand requires a running server; it may stop afterwards, so console calls still map their own failures.
func (a *API) authorizeAccessCommand(w http.ResponseWriter, r *http.Request, name string, action ServerAction) bool {
	if _, _, ok := a.authorizeServerName(w, r, name, action); !ok {
		return false
	}
	if name == naming.SystemLoginServer {
		writeError(w, r, newError(http.StatusConflict, "login_space_unsupported",
			"the login space has no game console, so it has no player list and no LuckPerms"))
		return false
	}
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return false
	}
	if !info.Ready {
		writeError(w, r, newError(http.StatusConflict, "not_running",
			"server is not running; wake it before changing access"))
		return false
	}
	return true
}

func writeConsoleError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrConsoleUnavailable) {
		writeError(w, r, newError(http.StatusServiceUnavailable, "console_unavailable",
			"server console is currently unreachable; wake the server and retry"))
		return
	}
	writeLookupError(w, r, err)
}

// unchangedReplies are the game's answers to a kick of nobody and to a ban or pardon that already applies; the last two are from before 1.13.
var unchangedReplies = []string{"No player was found", "Nothing changed", "cannot be found", "Could not unban player"}

func commandChangedNothing(reply string) bool {
	return slices.ContainsFunc(unchangedReplies, func(text string) bool { return strings.Contains(reply, text) })
}

// runAccessCommand requires charset-validated command fields and audits every command that may have changed something in the game.
func (a *API) runAccessCommand(ctx context.Context, w http.ResponseWriter, r *http.Request, name, command string, audit accessAudit) (string, bool) {
	if a.Console == nil {
		writeError(w, r, errConsoleNotConfigured)
		return "", false
	}
	out, err := a.Console.RunCommand(ctx, name, command)
	switch {
	case err == nil && commandChangedNothing(out):
		return out, true
	case err == nil:
		a.auditDetail(r, audit.action, name, audit.detail)
		return out, true
	case !consoleOutcomeUnknown(err):
		writeConsoleError(w, r, err)
		return "", false
	}
	audit.detail["result"] = "unknown"
	a.auditDetail(r, audit.action, name, audit.detail)
	writeError(w, r, newError(http.StatusBadGateway, "command_outcome_unknown",
		"the command may already have executed; check the console log before sending it again"))
	return "", false
}

type accessAudit struct {
	action string
	detail map[string]any
}

// consoleOutcomeUnknown reports a command that was sent and got no usable reply.
func consoleOutcomeUnknown(err error) bool {
	return errors.Is(err, ErrConsoleUnavailable) && !errors.Is(err, rcon.ErrDial)
}

// handleAccessPlayers returns raw output alongside best-effort counts and player names.
func (a *API) handleAccessPlayers(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !a.authorizeAccessCommand(w, r, name, ActionOperate) {
		return
	}
	if a.Console == nil {
		writeError(w, r, errConsoleNotConfigured)
		return
	}
	run := func(command string) (string, error) { return a.Console.RunCommand(r.Context(), name, command) }
	players, out, read, err := rcon.ListPlayers(run)
	if err != nil && out == "" {
		writeConsoleError(w, r, err)
		return
	}
	if !read {
		players.Online = int32(len(players.Names))
	}
	if players.Online > 0 {
		players.Names = rcon.PlainNames(run, players.Names)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "online": players.Online, "max": players.Max, "players": players.Names,
		"mc_uuids": a.playersByName(r.Context(), players.Names), "output": rcon.StripColors(out),
	})
}

// playersByName leaves out unknown players, and all of them when the read fails.
func (a *API) playersByName(ctx context.Context, names []string) map[string]string {
	if len(names) == 0 {
		return map[string]string{}
	}
	players, err := a.Repo.PlayersByName(ctx, names)
	if err != nil {
		log.Printf("access: read the players behind %d names: %v", len(names), err)
		return map[string]string{}
	}
	return players
}

// kickRequest omits free-text reasons to prevent RCON argument injection.
type kickRequest struct {
	Player string `json:"player"`
}

func (a *API) handleAccessKick(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body kickRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if !mcNameRe.MatchString(body.Player) {
		writeError(w, r, errInvalidPlayer)
		return
	}
	if !a.authorizeAccessCommand(w, r, name, ActionOperate) {
		return
	}
	out, ok := a.runAccessCommand(r.Context(), w, r, name, "kick "+body.Player,
		accessAudit{"access.kick", map[string]any{"player": body.Player}})
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "player": body.Player, "changed": !commandChangedNothing(out), "output": out,
	})
}
