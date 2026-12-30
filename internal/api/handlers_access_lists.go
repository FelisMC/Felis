package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/software"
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
		"the running server has not seen this player recently, or it kept the player's temporary ban; stop the server to change this player's ban")
	errAccessServerStarted = newError(http.StatusConflict, "server_transitioning",
		"the server started while the change was prepared; try again")
)

const accessWorldBusy = "wait for the server to stop or finish starting before changing its player lists"

// accessAction is the verb of a list change: add/remove on the whitelist, ban/pardon on the ban list.
type accessAction string

const (
	accessAdd    accessAction = "add"
	accessRemove accessAction = "remove"
	accessBan    accessAction = "ban"
	accessPardon accessAction = "pardon"
)

// accessListRequest identifies a new player by source and name, and a listed player by UUID.
type accessListRequest struct {
	Action accessAction `json:"action"`
	Player string       `json:"player,omitempty"`
	Source string       `json:"source,omitempty"`
	Joined bool         `json:"joined,omitempty"`
	UUID   string       `json:"uuid,omitempty"`
}

// validate leaves the canonical UUID in body.UUID for removals.
func (body *accessListRequest) validate(add, remove accessAction) error {
	switch body.Action {
	case add:
		if !mcNameRe.MatchString(body.Player) {
			return errInvalidPlayer
		}
		if (body.Source == "") == !body.Joined {
			return errAccessNeedsSource
		}
	case remove:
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

// accessEdit is a validated list change and the player it targets.
type accessEdit struct {
	action  accessAction
	adding  bool
	target  accessPlayer
	running bool
}

// prepareAccessEdit decodes, validates and authorizes a list change and resolves the player being added.
func (a *API) prepareAccessEdit(w http.ResponseWriter, r *http.Request, name string, add, remove accessAction) (accessEdit, bool) {
	var body accessListRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return accessEdit{}, false
	}
	if err := body.validate(add, remove); err != nil {
		writeError(w, r, err)
		return accessEdit{}, false
	}
	info, ok := a.authorizeAccessFiles(w, r, name)
	if !ok {
		return accessEdit{}, false
	}
	edit := accessEdit{
		action: body.Action, adding: body.Action == add,
		target: accessPlayer{UUID: body.UUID}, running: serverIsRunning(*info),
	}
	if !edit.adding {
		return edit, true
	}
	target, err := a.resolveAccessPlayer(r.Context(), info, body)
	if err != nil {
		writeFileEditError(w, r, err)
		return accessEdit{}, false
	}
	edit.target = target
	return edit, true
}

// apply adds entry for an addition, or removes the target and takes its listed name.
func (e *accessEdit) apply(l *accessList, entry any) (bool, error) {
	if e.adding {
		return l.add(entry, listedPlayer{UUID: e.target.UUID, Name: e.target.Name})
	}
	removed, ok := l.remove(e.target.UUID)
	if ok {
		e.target.Name = removed.Name
	}
	return ok, nil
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
	info, body, ok := a.loadAccessList(w, r, whitelistFile)
	if !ok {
		return
	}
	if enabled, known := a.whitelistEnabled(r.Context(), info); known {
		body["enabled"] = enabled
	}
	writeJSON(w, http.StatusOK, body)
}

func (a *API) handleAccessBanList(w http.ResponseWriter, r *http.Request) {
	if _, body, ok := a.loadAccessList(w, r, banListFile); ok {
		writeJSON(w, http.StatusOK, body)
	}
}

// loadAccessList returns the response body that both lists share.
func (a *API) loadAccessList(w http.ResponseWriter, r *http.Request, file accessFile) (*ServerInfo, map[string]any, bool) {
	name := r.PathValue("name")
	info, ok := a.authorizeAccessFiles(w, r, name)
	if !ok {
		return nil, nil, false
	}
	list, _, err := a.readAccessList(r.Context(), name, file)
	if err != nil {
		writeFileEditError(w, r, err)
		return nil, nil, false
	}
	players := list.listed()
	a.identifyOfflinePlayers(r.Context(), players)
	return info, map[string]any{"name": name, "players": players}, true
}

// identifyOfflinePlayers finds the players behind the UUIDs that a game derived from their names.
func (a *API) identifyOfflinePlayers(ctx context.Context, players []listedPlayer) {
	var names []string
	for _, p := range players {
		if p.Identity == identityOffline {
			names = append(names, p.Name)
		}
	}
	known := a.playersByName(ctx, names)
	for i, p := range players {
		if p.Identity == identityOffline {
			players[i].MCUUID = known[p.Name]
		}
	}
}

// whitelistEnabled reads the saved setting; a file edited while the game runs takes effect at the next start.
func (a *API) whitelistEnabled(ctx context.Context, info *ServerInfo) (enabled, known bool) {
	content, _, err := a.Files.Read(ctx, info.Name, serverPropsFile)
	if err != nil && !errors.Is(err, fileedit.ErrNotFound) {
		log.Printf("access: read the whitelist setting of %s: %v", info.Name, err)
		return false, false
	}
	if value, found := whitelistSetting(content); found {
		return value, true
	}
	// Managed software adds a missing setting as false at its next start.
	return false, info.Software != nil
}

func (a *API) handleAccessWhitelist(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	edit, ok := a.prepareAccessEdit(w, r, name, accessAdd, accessRemove)
	if !ok {
		return
	}
	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, accessWorldBusy)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := changeContext(r)
	defer cancel()
	changed, applied, err := a.changeWhitelist(ctx, name, &edit)
	detail := map[string]any{"mc_uuid": edit.target.UUID, "player": edit.target.Name}
	if err != nil {
		if changed {
			detail["state"] = "unknown"
			a.auditDetail(r, "access.whitelist."+string(edit.action), name, detail)
		}
		writeFileEditError(w, r, err)
		return
	}
	if changed {
		a.auditDetail(r, "access.whitelist."+string(edit.action), name, detail)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "action": edit.action, "player": edit.target, "changed": changed, "applied": applied,
	})
}

func (a *API) handleAccessWhitelistSwitch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.Enabled == nil {
		writeError(w, r, errBadRequest)
		return
	}
	info, ok := a.authorizeAccessFiles(w, r, name)
	if !ok {
		return
	}
	switchTo, applied := a.switchStoppedWhitelist, appliedNextStart
	if serverIsRunning(*info) {
		switchTo, applied = a.switchLiveWhitelist, appliedLive
	}
	if switchTo(w, r, name, *body.Enabled) {
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "enabled": *body.Enabled, "applied": applied})
	}
}

func whitelistAudit(enabled bool) accessAudit {
	if enabled {
		return accessAudit{"access.whitelist.on", map[string]any{}}
	}
	return accessAudit{"access.whitelist.off", map[string]any{}}
}

// switchLiveWhitelist puts back settings that wait for a restart, because the command makes the game write the whole file from its memory.
func (a *API) switchLiveWhitelist(w http.ResponseWriter, r *http.Request, name string, enabled bool) bool {
	release, ok := a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, accessWorldBusy)
	if !ok {
		return false
	}
	defer release()
	ctx, cancel := changeContext(r)
	defer cancel()
	before, _, err := a.readServerProps(ctx, name)
	if err != nil {
		writeFileEditError(w, r, err)
		return false
	}
	command := "whitelist off"
	if enabled {
		command = "whitelist on"
	}
	if _, ok := a.runAccessCommand(ctx, w, r, name, command, whitelistAudit(enabled)); !ok {
		return false
	}
	after, sum, err := a.readServerProps(ctx, name)
	if err == nil && !whitelistSaved(before, after, enabled) {
		_, err = a.Files.Write(ctx, name, serverPropsFile, setWhitelist(before, enabled), sum, sum == "")
	}
	if err != nil {
		writeFileEditError(w, r, err)
	}
	return err == nil
}

// readServerProps answers a missing server.properties with no content and no sum.
func (a *API) readServerProps(ctx context.Context, name string) (props []byte, sum string, err error) {
	props, sum, err = a.Files.Read(ctx, name, serverPropsFile)
	if errors.Is(err, fileedit.ErrNotFound) {
		return nil, "", nil
	}
	return props, sum, err
}

func (a *API) switchStoppedWhitelist(w http.ResponseWriter, r *http.Request, name string, enabled bool) bool {
	release, ok := a.holdStoppedWorld(w, r, name)
	if !ok {
		return false
	}
	defer release()
	ctx, cancel := changeContext(r)
	defer cancel()
	props, sum, err := a.readServerProps(ctx, name)
	if err != nil {
		writeFileEditError(w, r, err)
		return false
	}
	audit := whitelistAudit(enabled)
	_, err = a.Files.Write(ctx, name, serverPropsFile, setWhitelist(props, enabled), sum, sum == "")
	if err == nil {
		a.auditDetail(r, audit.action, name, audit.detail)
		return true
	}
	if fileOutcomeUnknown(err) {
		audit.detail["state"] = "unknown"
		a.auditDetail(r, audit.action, name, audit.detail)
	}
	writeFileEditError(w, r, err)
	return false
}

// holdStoppedWorld rechecks the state, because only the held world lock keeps a stopped game from loading a file while it changes.
func (a *API) holdStoppedWorld(w http.ResponseWriter, r *http.Request, name string) (release func(), ok bool) {
	release, ok = a.acquireFileWorld(w, r, name, maintenance.KindFileWrite, accessWorldBusy)
	if !ok {
		return nil, false
	}
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err == nil && !serverIsRunning(*info) {
		return release, true
	}
	release()
	if err != nil {
		writeLookupError(w, r, err)
	} else {
		writeError(w, r, errAccessServerStarted)
	}
	return nil, false
}

// changeWhitelist repeats the edit until a reloaded file still holds it.
func (a *API) changeWhitelist(ctx context.Context, name string, edit *accessEdit) (changed bool, applied accessApplied, err error) {
	entry := edit.target
	change := func(l *accessList) (bool, error) { return edit.apply(l, entry) }
	for range accessEditAttempts {
		edited, err := a.editAccessList(ctx, name, whitelistFile, change)
		if err != nil && applied == "" {
			return edited, "", err
		}
		if err != nil {
			log.Printf("access: check the whitelist of %s after a change: %v", name, err)
			return changed, appliedReloadFailed, nil
		}
		if !edited && applied == appliedLive {
			return changed, applied, nil
		}
		changed = changed || edited
		if applied = a.reloadWhitelist(ctx, name); applied != appliedLive {
			return changed, applied, nil
		}
	}
	return changed, appliedReloadFailed, nil
}

// reloadWhitelist reports reload_failed when the file is saved but a running game may not have reread it.
func (a *API) reloadWhitelist(ctx context.Context, name string) accessApplied {
	info, err := a.Cluster.GetServer(ctx, name)
	if err != nil {
		log.Printf("access: read the state of %s after a whitelist change: %v", name, err)
		return appliedReloadFailed
	}
	if !serverIsRunning(*info) {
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
	edit, ok := a.prepareAccessEdit(w, r, name, accessBan, accessPardon)
	if !ok {
		return
	}
	if edit.running {
		a.banLive(w, r, name, edit)
		return
	}

	release, ok := a.holdStoppedWorld(w, r, name)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := changeContext(r)
	defer cancel()
	entry := newBanEntry(edit.target, a.now())
	changed, err := a.editAccessList(ctx, name, banListFile, func(l *accessList) (bool, error) {
		return edit.apply(l, entry)
	})
	detail := map[string]any{"mc_uuid": edit.target.UUID, "player": edit.target.Name}
	if err != nil {
		if changed {
			detail["state"] = "unknown"
			a.auditDetail(r, "access.ban."+string(edit.action), name, detail)
		}
		writeFileEditError(w, r, err)
		return
	}
	if changed {
		a.auditDetail(r, "access.ban."+string(edit.action), name, detail)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "action": edit.action, "player": edit.target, "changed": changed, "applied": appliedNextStart,
	})
}

// banLive goes through the game's command so its in-memory ban list and file stay one record.
func (a *API) banLive(w http.ResponseWriter, r *http.Request, name string, edit accessEdit) {
	cache, err := a.readUserCache(r.Context(), name)
	if err != nil {
		writeFileEditError(w, r, err)
		return
	}
	player, ok := commandName(cache, edit.target.UUID, a.now())
	if !ok {
		writeError(w, r, errBanNeedsStop)
		return
	}
	ctx, cancel := changeContext(r)
	defer cancel()
	run := func(action accessAction) (string, bool) {
		return a.runAccessCommand(ctx, w, r, name, string(action)+" "+player,
			accessAudit{"access.ban." + string(action), map[string]any{"mc_uuid": edit.target.UUID, "player": player}})
	}
	out, ok := run(edit.action)
	if !ok {
		return
	}
	if edit.adding && commandChangedNothing(out) {
		list, _, err := a.readAccessList(ctx, name, banListFile)
		if err != nil {
			writeFileEditError(w, r, err)
			return
		}
		// The game refuses to ban a listed player again, even when that ban has an end.
		if old, _ := list.find(edit.target.UUID); old.temporary() {
			if out, ok = replaceBan(run); !ok {
				return
			}
			if commandChangedNothing(out) {
				writeError(w, r, errBanNeedsStop)
				return
			}
		}
	}
	edit.target.Name = player
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "action": edit.action, "player": edit.target, "changed": !commandChangedNothing(out), "applied": appliedLive, "output": out,
	})
}

// replaceBan returns the reply to the ban, because the game may refuse the pardon of a ban that has just ended.
func replaceBan(run func(accessAction) (string, bool)) (string, bool) {
	if _, ok := run(accessPardon); !ok {
		return "", false
	}
	return run(accessBan)
}

// authorizeAccessFiles keeps list changes at operate level and requires a running or fully stopped server.
func (a *API) authorizeAccessFiles(w http.ResponseWriter, r *http.Request, name string) (*ServerInfo, bool) {
	rec, _, ok := a.authorizeServerName(w, r, name, ActionOperate)
	if !ok {
		return nil, false
	}
	*r = *r.WithContext(withAuthorizedServerAction(r.Context(), rec, ActionOperate))

	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, false
	}
	if info.hibernated() {
		writeError(w, r, newError(http.StatusConflict, "hibernated",
			"wake or stop the server before changing its player lists"))
		return nil, false
	}
	if !serverIsRunning(*info) && !fullyStopped(*info) {
		writeError(w, r, newError(http.StatusConflict, "server_transitioning",
			"wait for the server to finish starting or stopping before changing its player lists"))
		return nil, false
	}
	err = a.Cluster.CheckFileAccess(r.Context(), name)
	if serverIsRunning(*info) {
		err = besidesBackup(err)
	}
	if err != nil {
		writeLookupError(w, r, maintenanceError(err, ""))
		return nil, false
	}
	return info, a.openWorldFiles(w, r, name)
}

func (a *API) resolveAccessPlayer(ctx context.Context, info *ServerInfo, body accessListRequest) (accessPlayer, error) {
	if body.Joined {
		cache, err := a.readUserCache(ctx, info.Name)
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
	name, err := a.thirdPartyName(ctx, sources, src, profile.MCUUID, profile.Name)
	if err != nil {
		return accessPlayer{}, err
	}
	player := accessPlayer{UUID: profile.MCUUID, Name: name}
	derived, err := a.derivesUUIDs(ctx, info)
	if err != nil {
		return accessPlayer{}, err
	}
	if derived {
		player.UUID = offlineUUID(player.Name)
	}
	return player, nil
}

// derivesUUIDs reports whether the game derives players' UUIDs from their names.
func (a *API) derivesUUIDs(ctx context.Context, info *ServerInfo) (bool, error) {
	if info.Software == nil || info.Software.Forwarding != software.ForwardingNone {
		return false, nil
	}
	switch software.Type(info.Software.Type) {
	case software.Vanilla:
		return true, nil
	case software.Custom:
		// Forwarding set up by hand shows only in the UUIDs the game has recorded.
		cache, err := a.readUserCache(ctx, info.Name)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(cache, func(p cachedProfile) bool { return p.UUID != offlineUUID(p.Name) }) {
			return false, nil
		}
	}
	return !info.LegacyForwarding, nil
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

// editAccessList reapplies change after a lost compare-and-swap; it also reports true with an error that leaves the outcome of the write open.
func (a *API) editAccessList(ctx context.Context, server string, file accessFile, change func(*accessList) (bool, error)) (bool, error) {
	for attempt := 1; ; attempt++ {
		list, sum, err := a.readAccessList(ctx, server, file)
		if err != nil {
			return false, err
		}
		changed, err := change(&list)
		if err != nil || !changed {
			return false, err
		}
		content, err := list.encode()
		if err != nil {
			return false, err
		}
		_, err = a.Files.Write(ctx, server, string(file), content, sum, sum == "")
		if err == nil {
			return true, nil
		}
		lost := errors.Is(err, fileedit.ErrConflict) || errors.Is(err, fileedit.ErrExists)
		if !lost || attempt == accessEditAttempts {
			return fileOutcomeUnknown(err), err
		}
	}
}
