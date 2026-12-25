package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// lpPatience ends the repeating of an unanswered command; lpTimeout covers a server that stops replying at all.
	lpPatience = 4 * time.Second
	lpTimeout  = 30 * time.Second
)

// withLuckPerms holds the server's RCON session for work and writes any error.
func (a *API) withLuckPerms(ctx context.Context, w http.ResponseWriter, r *http.Request, name string, work func(lpSession) error) bool {
	if a.Console == nil {
		writeError(w, r, errConsoleNotConfigured)
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, lpTimeout)
	defer cancel()
	var refused *apiError
	err := a.Console.RunExclusive(ctx, name, func(run runCommandFunc) error {
		err := work(lpSession{run: run})
		if errors.As(err, &refused) {
			return nil
		}
		return err
	})
	if err != nil {
		writeConsoleError(w, r, err)
		return false
	}
	if refused != nil {
		writeError(w, r, refused)
		return false
	}
	return true
}

func (a *API) handleAccessLuckPermsInfo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	player := r.PathValue("player")
	if !mcNameRe.MatchString(player) {
		writeError(w, r, errInvalidPlayer)
		return
	}
	if !a.authorizeAccessCommand(w, r, name, ActionManage) {
		return
	}
	var list lpList
	ok := a.withLuckPerms(r.Context(), w, r, name, func(s lpSession) (err error) {
		list, err = s.read(player)
		return err
	})
	if !ok {
		return
	}

	groups, permissions := []string{}, []lpEntry{}
	for _, e := range list.entries {
		if group, plain := e.plainGroup(); plain {
			groups = append(groups, group)
			continue
		}
		permissions = append(permissions, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"player": player, "read": list.read, "truncated": list.truncated,
		"groups": groups, "permissions": permissions, "output": strings.Join(list.lines, "\n"),
	})
}

// lpUndo is the request that restores what a change replaced.
type lpUndo struct {
	Action string `json:"action"`
	Value  *bool  `json:"value,omitempty"`
}

// lpEdit is one requested change; undo derives the way back from the entry that was there before.
type lpEdit struct {
	player, group string
	node, world   string
	// goal is the value the entry has afterwards, nil when it is removed.
	goal    *bool
	changes []lpChange
	undo    func(prior *lpEntry) *lpUndo
}

// settled reports whether the entry already is what the edit makes of it.
func (e lpEdit) settled(prior *lpEntry) bool {
	if prior == nil || e.goal == nil {
		return prior == nil && e.goal == nil
	}
	return prior.Value != nil && *prior.Value == *e.goal
}

type lpOutcome struct {
	result lpResult
	text   string
	undo   *lpUndo
}

// apply fills out as it goes, so a broken connection leaves the result reached so far.
func (s lpSession) apply(edit lpEdit, out *lpOutcome) error {
	before, err := s.read(edit.player)
	if err != nil {
		return err
	}
	prior, known := before.prior(edit.node, edit.world)
	for _, c := range edit.changes {
		result, line, err := s.change(edit, c, known && edit.settled(prior))
		if result == lpChanged || result == lpUnknown && out.result != lpChanged {
			out.result = result
		}
		if err != nil {
			return err
		}
		out.text = strings.TrimSpace(out.text + "\n" + line)
	}
	if known && out.result == lpChanged {
		out.undo = edit.undo(prior)
	}
	return nil
}

// editLuckPerms finishes a started change after the client leaves and audits every change that may have taken effect.
func (a *API) editLuckPerms(w http.ResponseWriter, r *http.Request, name, action string, edit lpEdit) (lpOutcome, bool) {
	if !a.authorizeAccessCommand(w, r, name, ActionManage) {
		return lpOutcome{}, false
	}
	out := lpOutcome{result: lpUnchanged}
	ok := a.withLuckPerms(context.WithoutCancel(r.Context()), w, r, name, func(s lpSession) error {
		return s.apply(edit, &out)
	})
	if out.result != lpUnchanged {
		a.auditDetail(r, action, name, map[string]any{
			"player": edit.player, "node": edit.node, "world": edit.world, "result": out.result,
		})
	}
	return out, ok
}

type permissionRequest struct {
	Action string `json:"action"`
	Player string `json:"player"`
	Node   string `json:"node"`
	Value  *bool  `json:"value,omitempty"` // nil grants; false explicitly denies
	World  string `json:"world,omitempty"` // empty means global
}

func (body permissionRequest) edit() (lpEdit, error) {
	if !mcNameRe.MatchString(body.Player) {
		return lpEdit{}, errInvalidPlayer
	}
	if !lpNodeRe.MatchString(body.Node) {
		return lpEdit{}, errInvalidNode
	}
	scope := ""
	if body.World != "" {
		if !lpWorldRe.MatchString(body.World) {
			return lpEdit{}, errInvalidWorld
		}
		scope = " world=" + body.World
	}
	edit := lpEdit{player: body.Player, node: body.Node, world: body.World}
	command := "lp user " + body.Player + " permission "
	switch body.Action {
	case "set":
		value := body.Value == nil || *body.Value
		edit.goal = &value
		edit.changes = []lpChange{{
			command: command + "set " + body.Node + " " + strconv.FormatBool(value) + scope,
			done:    fmt.Sprintf("set %s to %t for %s in context", body.Node, value, body.Player),
			nothing: fmt.Sprintf("%s already has %s set in context", body.Player, body.Node),
		}}
		edit.undo = func(prior *lpEntry) *lpUndo { return undoSet(prior, value) }
	case "unset":
		edit.changes = []lpChange{{
			command: command + "unset " + body.Node + scope,
			done:    fmt.Sprintf("unset %s for %s in context", body.Node, body.Player),
			nothing: fmt.Sprintf("%s does not have %s set in context", body.Player, body.Node),
		}, {
			command: command + "unsettemp " + body.Node + scope,
			done:    fmt.Sprintf("unset temporary permission %s for %s in context", body.Node, body.Player),
			nothing: fmt.Sprintf("%s does not have %s set temporarily in context", body.Player, body.Node),
		}}
		edit.undo = undoUnset
	default:
		return lpEdit{}, errInvalidAction
	}
	return edit, nil
}

func undoSet(prior *lpEntry, value bool) *lpUndo {
	if prior == nil {
		return &lpUndo{Action: "unset"}
	}
	if prior.Value == nil || *prior.Value == value {
		return nil
	}
	return &lpUndo{Action: "set", Value: prior.Value}
}

func undoUnset(prior *lpEntry) *lpUndo {
	if prior == nil || prior.Value == nil {
		return nil
	}
	return &lpUndo{Action: "set", Value: prior.Value}
}

func (a *API) handleAccessPermission(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body permissionRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	edit, err := body.edit()
	if err != nil {
		writeError(w, r, err)
		return
	}
	out, ok := a.editLuckPerms(w, r, name, "access.permission."+body.Action, edit)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "action": body.Action, "player": body.Player, "node": body.Node,
		"result": out.result, "undo": out.undo, "output": out.text,
	})
}

type groupRequest struct {
	Action string `json:"action"`
	Player string `json:"player"`
	Group  string `json:"group"`
}

func (body groupRequest) edit() (lpEdit, error) {
	if !mcNameRe.MatchString(body.Player) {
		return lpEdit{}, errInvalidPlayer
	}
	if !lpGroupRe.MatchString(body.Group) {
		return lpEdit{}, errInvalidGroup
	}
	edit := lpEdit{player: body.Player, group: body.Group, node: lpGroupPrefix + body.Group}
	command := "lp user " + body.Player + " parent "
	switch body.Action {
	case "add":
		edit.goal = new(true)
		edit.changes = []lpChange{{
			command: command + "add " + body.Group,
			done:    fmt.Sprintf("%s now inherits permissions from %s", body.Player, body.Group),
			nothing: fmt.Sprintf("%s already inherits from %s", body.Player, body.Group),
		}}
		edit.undo = func(prior *lpEntry) *lpUndo {
			if prior != nil {
				return nil
			}
			return &lpUndo{Action: "remove"}
		}
	case "remove":
		edit.changes = []lpChange{{
			command: command + "remove " + body.Group,
			done:    fmt.Sprintf("%s no longer inherits permissions from %s", body.Player, body.Group),
			nothing: fmt.Sprintf("%s does not inherit from %s", body.Player, body.Group),
		}, {
			command: command + "removetemp " + body.Group,
			done:    fmt.Sprintf("%s no longer temporarily inherits permissions from %s", body.Player, body.Group),
			nothing: fmt.Sprintf("%s does not temporarily inherit from %s", body.Player, body.Group),
		}}
		edit.undo = func(prior *lpEntry) *lpUndo {
			if prior == nil {
				return nil
			}
			return &lpUndo{Action: "add"}
		}
	default:
		return lpEdit{}, errInvalidAction
	}
	return edit, nil
}

func (a *API) handleAccessGroup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body groupRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	edit, err := body.edit()
	if err != nil {
		writeError(w, r, err)
		return
	}
	out, ok := a.editLuckPerms(w, r, name, "access.group."+body.Action, edit)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "action": body.Action, "player": body.Player, "group": body.Group,
		"result": out.result, "undo": out.undo, "output": out.text,
	})
}
