package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/google/uuid"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
)

// accessApplied tells the panel when a list change reaches the game.
type accessApplied string

const (
	appliedLive         accessApplied = "live"
	appliedNextStart    accessApplied = "next_start"
	appliedReloadFailed accessApplied = "reload_failed"
)

// accessEditAttempts bounds retries after another writer changes the file between read and write.
const accessEditAttempts = 3

const accessChangeTimeout = 3 * time.Minute

// changeContext lets a started change finish its follow-up steps after the client leaves.
func changeContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), accessChangeTimeout)
}

var (
	errAccessNeedsSource = newError(http.StatusBadRequest, "bad_request",
		"choose an authentication source, or joined to match players who have joined this server")
	errPlayerNotJoined = newError(http.StatusNotFound, "joined_player_not_found",
		"no player with this name has joined this server")
	errBanNeedsStop = newError(http.StatusConflict, "ban_needs_stop",
		"while the server runs it can only ban or pardon players it has seen recently; stop the server to change this player's ban")
	errAccessServerStarted = newError(http.StatusConflict, "server_transitioning",
		"the server started while the change was prepared; try again")
)

const accessWorldBusy = "wait for the server to stop or finish starting before changing its player lists"

// accessListRequest identifies a new player by source and name, and a listed player by UUID.
type accessListRequest struct {
	Action string `json:"action"`
	Player string `json:"player,omitempty"`
	Source string `json:"source,omitempty"`
	Joined bool   `json:"joined,omitempty"`
	UUID   string `json:"uuid,omitempty"`
}

// validate leaves the canonical UUID in body.UUID for removals.
func (body *accessListRequest) validate(addAction, removeAction string) error {
	switch body.Action {
	case addAction:
		if !mcNameRe.MatchString(body.Player) {
			return errInvalidPlayer
		}
		if (body.Source == "") == !body.Joined {
			return errAccessNeedsSource
		}
	case removeAction:
		id, err := uuid.Parse(body.UUID)
		if err != nil {
			return errBadMCUUID
		}
		body.UUID = id.String()
	default:
		return errInvalidAction
	}
	return nil
}

func (a *API) handleAccessSources(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := a.authorizeServerName(w, r, r.PathValue("name"), ActionOperate); !ok {
		return
	}
	configured, err := a.currentAuthSources(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	type sourceView struct {
		Tag             string `json:"tag"`
		LookupAvailable bool   `json:"lookup_available"`
	}
	sources := make([]sourceView, 0, len(configured))
	for _, src := range configured {
		sources = append(sources, sourceView{src.Tag, src.Identity || profileAPIBase(src) != ""})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": sources})
}

func (a *API) handleAccessWhitelistList(w http.ResponseWriter, r *http.Request) {
	a.serveAccessList(w, r, whitelistFile)
}

func (a *API) handleAccessBanList(w http.ResponseWriter, r *http.Request) {
	a.serveAccessList(w, r, banListFile)
}

func (a *API) serveAccessList(w http.ResponseWriter, r *http.Request, file accessFile) {
	name := r.PathValue("name")
	if _, ok := a.authorizeAccessFiles(w, r, name); !ok {
		return
	}
	list, _, err := a.readAccessList(r.Context(), name, file)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "players": list.listed()})
}

func (a *API) handleAccessWhitelist(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body accessListRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if err := body.validate("add", "remove"); err != nil {
		writeError(w, r, err)
		return
	}
	if _, ok := a.authorizeAccessFiles(w, r, name); !ok {
		return
	}
	target := accessPlayer{UUID: body.UUID}
	if body.Action == "add" {
		var err error
		if target, err = a.resolveAccessPlayer(r.Context(), name, body); err != nil {
			writeFileEditError(w, r, err)
			return
		}
	}

	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, accessWorldBusy)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := changeContext(r)
	defer cancel()
	changed := false
	_, err := a.editAccessList(ctx, name, whitelistFile, func(l *accessList) bool {
		if body.Action == "add" {
			changed = l.add(target, listedPlayer{UUID: target.UUID, Name: target.Name})
			return changed
		}
		var removed listedPlayer
		removed, changed = l.remove(target.UUID)
		if changed {
			target.Name = removed.Name
		}
		return changed
	})
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}

	applied := a.reloadWhitelist(ctx, name)
	a.auditDetail(r, "access.whitelist."+body.Action, name, map[string]any{"mc_uuid": target.UUID, "player": target.Name})
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "action": body.Action, "player": target, "changed": changed, "applied": applied,
	})
}

// reloadWhitelist reports reload_failed when the file is saved but a running game did not reread it.
func (a *API) reloadWhitelist(ctx context.Context, name string) accessApplied {
	info, err := a.Cluster.GetServer(ctx, name)
	if err != nil || !serverIsRunning(*info) {
		return appliedNextStart
	}
	if a.Console == nil {
		return appliedReloadFailed
	}
	if _, err := a.Console.RunCommand(ctx, name, "whitelist reload"); err != nil {
		log.Printf("access: reload the whitelist of %s: %v", name, err)
		return appliedReloadFailed
	}
	return appliedLive
}

func (a *API) handleAccessBan(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body accessListRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if err := body.validate("ban", "pardon"); err != nil {
		writeError(w, r, err)
		return
	}
	running, ok := a.authorizeAccessFiles(w, r, name)
	if !ok {
		return
	}
	target := accessPlayer{UUID: body.UUID}
	if body.Action == "ban" {
		var err error
		if target, err = a.resolveAccessPlayer(r.Context(), name, body); err != nil {
			writeFileEditError(w, r, err)
			return
		}
	}
	if running {
		a.banLive(w, r, name, body.Action, target)
		return
	}

	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, accessWorldBusy)
	if !ok {
		return
	}
	defer release()
	// Only the held world lock keeps a stopped game from loading its bans while the file changes.
	if info, err := a.Cluster.GetServer(r.Context(), name); err != nil || serverIsRunning(*info) {
		writeError(w, r, errAccessServerStarted)
		return
	}
	ctx, cancel := changeContext(r)
	defer cancel()
	changed := false
	now := a.now()
	_, err := a.editAccessList(ctx, name, banListFile, func(l *accessList) bool {
		if body.Action == "ban" {
			changed = l.add(newBanEntry(target, now), listedPlayer{UUID: target.UUID, Name: target.Name})
			return changed
		}
		var removed listedPlayer
		removed, changed = l.remove(target.UUID)
		if changed {
			target.Name = removed.Name
		}
		return changed
	})
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	a.auditDetail(r, "access.ban."+body.Action, name, map[string]any{"mc_uuid": target.UUID, "player": target.Name})
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "action": body.Action, "player": target, "changed": changed, "applied": appliedNextStart,
	})
}

// banLive goes through the game's command so its in-memory ban list and file stay one record.
func (a *API) banLive(w http.ResponseWriter, r *http.Request, name, verb string, target accessPlayer) {
	cache, err := a.readUserCache(r.Context(), name)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	player, ok := commandName(cache, target.UUID, a.now())
	if !ok {
		writeError(w, r, errBanNeedsStop)
		return
	}
	if a.Console == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "console_unavailable",
			"console subsystem is not configured"))
		return
	}
	ctx, cancel := changeContext(r)
	defer cancel()
	out, err := a.Console.RunCommand(ctx, name, verb+" "+player)
	switch {
	case errors.Is(err, ErrConsoleUnavailable):
		writeError(w, r, newError(http.StatusServiceUnavailable, "console_unavailable",
			"server console is currently unreachable; wake the server and retry"))
		return
	case err != nil:
		writeLookupError(w, r, err)
		return
	}
	target.Name = player
	a.auditDetail(r, "access.ban."+verb, name, map[string]any{"mc_uuid": target.UUID, "player": player})
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "action": verb, "player": target, "changed": true, "applied": appliedLive, "output": out,
	})
}

// authorizeAccessFiles keeps list changes at operate level and requires a running or fully stopped server.
func (a *API) authorizeAccessFiles(w http.ResponseWriter, r *http.Request, name string) (running bool, ok bool) {
	rec, _, ok := a.authorizeServerName(w, r, name, ActionOperate)
	if !ok {
		return false, false
	}
	*r = *r.WithContext(withAuthorizedServerAction(r.Context(), rec, ActionOperate))

	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return false, false
	}
	if info.hibernated() {
		writeError(w, r, newError(http.StatusConflict, "hibernated",
			"wake or stop the server before changing its player lists"))
		return false, false
	}
	running = serverIsRunning(*info)
	if !running && (info.Ready || info.DesiredState != string(v1alpha1.DesiredStopped) ||
		info.Phase == string(v1alpha1.PhaseStarting) || info.Phase == string(v1alpha1.PhaseStopping)) {
		writeError(w, r, newError(http.StatusConflict, "server_transitioning",
			"wait for the server to finish starting or stopping before changing its player lists"))
		return false, false
	}
	if err := a.Cluster.CheckFileAccess(r.Context(), name); err != nil {
		writeLookupError(w, r, maintenanceError(err, ""))
		return false, false
	}
	if a.Files == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "files_unavailable",
			"the file editor is not configured"))
		return false, false
	}
	// Create the PVC before first start or after archival; the StatefulSet adopts it on start.
	exists, err := a.Cluster.WorldVolumeExists(r.Context(), name)
	if err != nil {
		writeError(w, r, err)
		return false, false
	}
	if !exists {
		if err := a.Cluster.EnsureWorldVolume(r.Context(), name); err != nil {
			writeLookupError(w, r, err)
			return false, false
		}
	}
	return running, true
}

func (a *API) resolveAccessPlayer(ctx context.Context, server string, body accessListRequest) (accessPlayer, error) {
	if body.Joined {
		cache, err := a.readUserCache(ctx, server)
		if err != nil {
			return accessPlayer{}, err
		}
		if p, ok := joinedProfile(cache, body.Player); ok {
			return p, nil
		}
		return accessPlayer{}, errPlayerNotJoined
	}
	sources, err := a.currentAuthSources(ctx)
	if err != nil {
		return accessPlayer{}, err
	}
	src, found := findAuthSourceByTag(sources, body.Source)
	if !found {
		return accessPlayer{}, errAuthSourceUnknown
	}
	profile, err := lookupSourceProfile(ctx, src, body.Player)
	if err != nil {
		return accessPlayer{}, err
	}
	return accessPlayer{UUID: profile.MCUUID, Name: gameProfileName(ctx, sources, src, profile.Name)}, nil
}

// readAccessList treats a missing file as an empty list; the empty hash makes the next write create-only.
func (a *API) readAccessList(ctx context.Context, server string, file accessFile) (accessList, string, error) {
	content, sum, err := a.Files.Read(ctx, server, string(file))
	if errors.Is(err, fileedit.ErrNotFound) {
		return accessList{}, "", nil
	}
	if err != nil {
		return accessList{}, "", err
	}
	list, err := parseAccessList(content)
	return list, sum, err
}

func (a *API) readUserCache(ctx context.Context, server string) ([]cachedProfile, error) {
	content, _, err := a.Files.Read(ctx, server, userCacheFile)
	if errors.Is(err, fileedit.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseUserCache(content), nil
}

// editAccessList rereads and reapplies change after a lost compare-and-swap so a concurrent edit is never overwritten.
func (a *API) editAccessList(ctx context.Context, server string, file accessFile, change func(*accessList) bool) (accessList, error) {
	for attempt := 1; ; attempt++ {
		list, sum, err := a.readAccessList(ctx, server, file)
		if err != nil {
			return accessList{}, err
		}
		if !change(&list) {
			return list, nil
		}
		content, err := list.encode()
		if err != nil {
			return accessList{}, err
		}
		_, err = a.Files.Write(ctx, server, string(file), content, sum, sum == "")
		if err == nil {
			return list, nil
		}
		lost := errors.Is(err, fileedit.ErrConflict) || errors.Is(err, fileedit.ErrExists)
		if !lost || attempt == accessEditAttempts {
			return accessList{}, err
		}
	}
}
