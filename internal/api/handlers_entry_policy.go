package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
)

const entryPolicyKey = "player_entry_policy"

type entryPolicy struct {
	UseLobby           bool   `json:"useLobby"`
	Mode               string `json:"mode"`
	DefaultServer      string `json:"defaultServer"`
	RequireAccountLink bool   `json:"requireAccountLink"`
	OfflineAction      string `json:"offlineAction"`
	WaitingSpace       string `json:"waitingSpace"`
	FallbackServer     string `json:"fallbackServer"`
}

type entryPolicyView struct {
	entryPolicy
	Revision        string `json:"revision"`
	AcceptLobbyEULA bool   `json:"acceptLobbyEula,omitempty"`
	// AutomaticServer is the implied default server; it is ignored on save.
	AutomaticServer string `json:"automaticServer,omitempty"`
}

func defaultEntryPolicy(noLobby, lobbyDisabled, teamMode bool) entryPolicy {
	p := entryPolicy{
		UseLobby:           true,
		Mode:               string(EntryModeDomain),
		RequireAccountLink: !teamMode,
		OfflineAction:      string(OfflineActionWake),
		WaitingSpace:       string(WaitingSpaceLobby),
	}
	if noLobby || lobbyDisabled {
		p.UseLobby = false
		p.WaitingSpace = string(WaitingSpaceLogin)
	}
	return p
}

// withoutLobby moves a policy saved while the lobby existed onto the login space.
func (p entryPolicy) withoutLobby() entryPolicy {
	p.UseLobby = false
	if p.Mode == string(EntryModeLobby) {
		p.Mode = string(EntryModeDomain)
	}
	p.WaitingSpace = string(WaitingSpaceLogin)
	return p
}

// leadsToLobby reports whether an address that names no server leads to the lobby.
func (p entryPolicy) leadsToLobby() bool {
	return p.UseLobby && (p.Mode == string(EntryModeLobby) || p.DefaultServer == "")
}

// valid checks a policy; without an enabled lobby, linked players wait in the login space instead.
func (p entryPolicy) valid(noLobby bool) bool {
	if p.Mode != string(EntryModeLobby) && p.Mode != string(EntryModeDirect) && p.Mode != string(EntryModeDomain) {
		return false
	}
	if p.OfflineAction != string(OfflineActionWake) && p.OfflineAction != string(OfflineActionFallback) && p.OfflineAction != string(OfflineActionDisconnect) {
		return false
	}
	if p.WaitingSpace != string(WaitingSpaceLogin) && p.WaitingSpace != string(WaitingSpaceLobby) {
		return false
	}
	if noLobby && p.UseLobby {
		return false
	}
	if !p.UseLobby && (p.Mode == string(EntryModeLobby) || p.WaitingSpace == string(WaitingSpaceLobby)) {
		return false
	}
	if p.UseLobby && p.RequireAccountLink && p.WaitingSpace != string(WaitingSpaceLobby) {
		return false
	}
	if p.Mode == string(EntryModeDirect) && p.DefaultServer == "" {
		return false
	}
	if p.OfflineAction == string(OfflineActionFallback) && (p.FallbackServer == "" || p.FallbackServer == p.DefaultServer) {
		return false
	}
	for _, name := range []string{p.DefaultServer, p.FallbackServer} {
		if name != "" && (naming.ValidateServerName(name) != nil || naming.IsSystemServer(name)) {
			return false
		}
	}
	return true
}

func (a *API) readEntryPolicy(ctx context.Context) (entryPolicyView, []byte, error) {
	mode, err := a.effectiveMode(ctx)
	if err != nil {
		return entryPolicyView{}, nil, err
	}
	return a.readEntryPolicyForMode(ctx, mode == ModeTeam)
}

// LoginSpaceNeeded reports whether the player entry policy sends any player to the login space.
func (a *API) LoginSpaceNeeded(ctx context.Context) (bool, error) {
	policy, _, err := a.readEntryPolicy(ctx)
	if err != nil {
		return false, err
	}
	waitsThere := policy.OfflineAction == string(OfflineActionWake) && policy.WaitingSpace == string(WaitingSpaceLogin)
	return policy.RequireAccountLink || waitsThere, nil
}

func (a *API) readEntryPolicyForMode(ctx context.Context, teamMode bool) (entryPolicyView, []byte, error) {
	view := entryPolicyView{entryPolicy: defaultEntryPolicy(a.NoLobby, a.LobbyDisabledByDefault, teamMode)}
	raw, err := a.Repo.GetSetting(ctx, entryPolicyKey)
	if errors.Is(err, ErrNotFound) {
		raw = nil
	} else if err != nil {
		return view, nil, err
	} else {
		view.entryPolicy = entryPolicy{UseLobby: !a.NoLobby}
		if err = json.Unmarshal(raw, &view.entryPolicy); err != nil {
			return view, nil, err
		}
	}
	if a.NoLobby {
		view.entryPolicy = view.entryPolicy.withoutLobby()
	}
	if !view.entryPolicy.valid(a.NoLobby) {
		return view, nil, errors.New("invalid player entry policy")
	}
	view.Revision = revisionOf(view.entryPolicy)
	return view, raw, nil
}

var errEntryTarget = newError(http.StatusConflict, "entry_target",
	"the player entry policy sends players to this server; choose another server there first")

func (a *API) entryDoesNotTarget(w http.ResponseWriter, r *http.Request, name string) bool {
	view, _, err := a.readEntryPolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if view.DefaultServer == name || view.FallbackServer == name {
		writeError(w, r, errEntryTarget)
		return false
	}
	return true
}

// impliedEntryServer picks the only server, or the oldest one when no root domain can tell several apart.
func impliedEntryServer(servers []ServerInfo, owners map[string]ServerOwnership, rootDomain string) string {
	candidates := slices.DeleteFunc(slices.Clone(servers), func(s ServerInfo) bool {
		return naming.IsSystemServer(s.Name) || owners[s.Name].Retire != nil
	})
	if len(candidates) == 0 || len(candidates) > 1 && rootDomain != "" {
		return ""
	}
	oldest := slices.MinFunc(candidates, func(a, b ServerInfo) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.Name, b.Name))
	})
	return oldest.Name
}

func (a *API) impliedEntryTarget(ctx context.Context, p entryPolicy) (string, error) {
	if p.Mode != string(EntryModeDomain) || p.DefaultServer != "" || p.UseLobby {
		return "", nil
	}
	servers, err := a.Cluster.ListServers(ctx)
	if err != nil {
		return "", err
	}
	owners, err := a.Repo.ServerOwners(ctx)
	if err != nil {
		return "", err
	}
	return impliedEntryServer(servers, owners, a.RootDomain), nil
}

type EntryVia string

const (
	EntryViaDirect EntryVia = "direct"
	EntryViaLobby  EntryVia = "lobby"
)

// ServerEntry says how players reach a server through the bare address of the host.
type ServerEntry struct {
	Via EntryVia `json:"via"`
	// Address is an IP without a port, empty when it is unknown or hidden from the viewer.
	Address string `json:"address,omitempty"`
}

// bareEntry is where the bare address of the host leads; the zero value leads to no server.
type bareEntry struct {
	lobby   bool
	server  string
	address string
}

func (e bareEntry) withoutAddress() bareEntry {
	e.address = ""
	return e
}

func (e bareEntry) to(name string) *ServerEntry {
	switch {
	case naming.IsSystemServer(name):
		return nil
	case e.lobby:
		return &ServerEntry{Via: EntryViaLobby, Address: e.address}
	case e.server == name:
		return &ServerEntry{Via: EntryViaDirect, Address: e.address}
	}
	return nil
}

// readBareEntry returns the zero value when a root domain gives every server its own address, or when the policy cannot be read.
func (a *API) readBareEntry(ctx context.Context) bareEntry {
	if a.RootDomain != "" {
		return bareEntry{}
	}
	view, _, err := a.readEntryPolicy(ctx)
	if err != nil {
		log.Printf("api: server entry policy (request_id=%s): %v", requestIDFromContext(ctx), err)
		return bareEntry{}
	}
	implied, err := a.impliedEntryTarget(ctx, view.entryPolicy)
	if err != nil {
		log.Printf("api: implied entry server (request_id=%s): %v", requestIDFromContext(ctx), err)
		return bareEntry{}
	}
	return bareEntry{
		lobby:   view.leadsToLobby(),
		server:  cmp.Or(view.DefaultServer, implied),
		address: a.Cluster.PublicIP(),
	}
}

func (a *API) handleGetEntryPolicy(w http.ResponseWriter, r *http.Request) {
	view, _, err := a.readEntryPolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	view.AutomaticServer, err = a.impliedEntryTarget(r.Context(), view.entryPolicy)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) handleInternalEntryPolicy(w http.ResponseWriter, r *http.Request) {
	view, _, err := a.readEntryPolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	implied, err := a.impliedEntryTarget(r.Context(), view.entryPolicy)
	if err != nil {
		writeError(w, r, err)
		return
	}
	view.DefaultServer = cmp.Or(view.DefaultServer, implied)
	writeJSON(w, http.StatusOK, view)
}

func (a *API) syncLobbyServer(ctx context.Context, useLobby bool) error {
	if useLobby {
		if err := a.checkGameHost(ctx); err != nil {
			return err
		}
		if err := a.Cluster.EnsureSystemLobby(ctx, a.LobbyImage); err != nil {
			if errors.Is(err, ErrNotFound) {
				return newError(http.StatusServiceUnavailable, "service_unavailable", "lobby server is not provisioned")
			}
			return err
		}
		return nil
	}
	if err := a.Cluster.SetDesiredState(ctx, naming.SystemLobbyServer, v1alpha1.DesiredStopped); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// targets lists the servers the policy names.
func (p entryPolicy) targets() []string {
	return slices.DeleteFunc([]string{p.DefaultServer, p.FallbackServer}, func(name string) bool { return name == "" })
}

// doomedEntryTarget returns the server of the policy that is being deleted, or an empty name.
func (a *API) doomedEntryTarget(ctx context.Context, p entryPolicy) (string, error) {
	for _, name := range p.targets() {
		rec, err := a.Repo.ServerByName(ctx, name)
		if err != nil {
			return "", err
		}
		if rec.Retire != nil && rec.Retire.Delete {
			return name, nil
		}
	}
	return "", nil
}

func errEntryTargetRetiring(name string) *apiError {
	return newError(http.StatusConflict, "entry_target_retiring", "%s is being deleted; choose another server", name)
}

// withdrawEntryPolicy puts the previous policy back unless a newer save already replaced the refused one.
func (a *API) withdrawEntryPolicy(ctx context.Context, refused []byte, previous entryPolicy) error {
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	raw, _ := json.Marshal(previous)
	err := a.Repo.CompareAndSetSetting(ctx, entryPolicyKey, refused, raw)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	return err
}

// checkEntryTargets refuses a policy that names a missing server or one that is being deleted.
func (a *API) checkEntryTargets(ctx context.Context, p entryPolicy) error {
	for _, name := range p.targets() {
		if _, err := a.Cluster.GetServer(ctx, name); err != nil {
			return err
		}
	}
	doomed, err := a.doomedEntryTarget(ctx, p)
	if err != nil {
		return err
	}
	if doomed != "" {
		return errEntryTargetRetiring(doomed)
	}
	return nil
}

// storeEntryPolicy saves next unless the stored policy is no longer expected, and returns what it stored.
func (a *API) storeEntryPolicy(ctx context.Context, expected []byte, previous, next entryPolicy) ([]byte, error) {
	raw, _ := json.Marshal(next)
	if err := a.Repo.CompareAndSetSetting(ctx, entryPolicyKey, expected, raw); err != nil {
		return nil, err
	}
	// A deletion requested since checkEntryTargets did not see this policy.
	doomed, _ := a.doomedEntryTarget(ctx, next)
	if doomed == "" {
		return raw, nil
	}
	if err := a.withdrawEntryPolicy(ctx, raw, previous); err != nil {
		return nil, err
	}
	return nil, errEntryTargetRetiring(doomed)
}

// setDefaultServer makes name the default server and returns what puts the previous policy back.
func (a *API) setDefaultServer(ctx context.Context, name string) (undo func() error, err error) {
	current, expected, err := a.readEntryPolicy(ctx)
	if err != nil {
		return nil, err
	}
	next := current.entryPolicy
	next.DefaultServer = name
	if next.Mode == string(EntryModeLobby) || !next.valid(a.NoLobby) {
		return nil, newError(http.StatusConflict, "default_server_refused",
			"%s cannot be the default server: the player entry policy sends every player to the lobby or uses this server as the fallback", name)
	}
	if err := a.checkEntryTargets(ctx, next); errors.Is(err, ErrNotFound) {
		return nil, newError(http.StatusNotFound, "not_found", "no server is named %s", strings.Join(next.targets(), " or "))
	} else if err != nil {
		return nil, err
	}
	raw, err := a.storeEntryPolicy(ctx, expected, current.entryPolicy, next)
	if err != nil {
		return nil, err
	}
	return func() error { return a.withdrawEntryPolicy(ctx, raw, current.entryPolicy) }, nil
}

// setEntryPolicyRequest tells an absent switch from one that is turned off.
type setEntryPolicyRequest struct {
	entryPolicyView
	UseLobby           *bool `json:"useLobby"`
	RequireAccountLink *bool `json:"requireAccountLink"`
}

func (a *API) handleSetEntryPolicy(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body setEntryPolicyRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.UseLobby == nil || body.RequireAccountLink == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "useLobby and requireAccountLink are required"))
		return
	}
	next := body.entryPolicy
	next.UseLobby, next.RequireAccountLink = *body.UseLobby, *body.RequireAccountLink
	if !next.valid(a.NoLobby) {
		writeError(w, r, newError(400, "bad_request", "invalid entry mode, target or offline policy"))
		return
	}
	if err := a.checkEntryTargets(r.Context(), next); err != nil {
		writeLookupError(w, r, err)
		return
	}
	current, expected, err := a.readEntryPolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Revision != current.Revision {
		writeError(w, r, newError(409, "conflict", "player entry policy changed; reload before saving"))
		return
	}
	lobbyChanged := next.UseLobby != current.UseLobby
	persistLobbyEULA, err := a.checkLobbyEULAOnEnable(r.Context(), lobbyChanged && next.UseLobby, body.AcceptLobbyEULA)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if persistLobbyEULA {
		if err := a.Repo.SetSetting(r.Context(), lobbyEULAAcceptedKey, []byte("true")); err != nil {
			writeError(w, r, err)
			return
		}
	}
	var lobbySwitch []byte
	if lobbyChanged {
		if lobbySwitch, err = a.switchLobby(r.Context(), next.UseLobby); err != nil {
			writeLookupError(w, r, err)
			return
		}
	}
	_, err = a.storeEntryPolicy(r.Context(), expected, current.entryPolicy, next)
	a.finishLobbySwitch(r.Context(), lobbySwitch, err)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.audit(r, "platform.entry_policy", "platform")
	a.handleGetEntryPolicy(w, r)
}
