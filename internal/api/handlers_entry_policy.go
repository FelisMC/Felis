package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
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

func (a *API) entryDoesNotTarget(w http.ResponseWriter, r *http.Request, name string) bool {
	view, _, err := a.readEntryPolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if view.DefaultServer == name || view.FallbackServer == name {
		writeError(w, r, newError(http.StatusConflict, "entry_target",
			"the player entry policy sends players to this server; choose another server there first"))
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

func (a *API) handleSetEntryPolicy(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body entryPolicyView
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if !body.entryPolicy.valid(a.NoLobby) {
		writeError(w, r, newError(400, "bad_request", "invalid entry mode, target or offline policy"))
		return
	}
	for _, name := range []string{body.DefaultServer, body.FallbackServer} {
		if name == "" {
			continue
		}
		if _, err := a.Cluster.GetServer(r.Context(), name); err != nil {
			writeLookupError(w, r, err)
			return
		}
		rec, err := a.Repo.ServerByName(r.Context(), name)
		if err != nil {
			writeLookupError(w, r, err)
			return
		}
		if rec.Retire != nil && rec.Retire.Delete {
			writeError(w, r, newError(http.StatusConflict, "entry_target_retiring", "%s is being deleted; choose another server", name))
			return
		}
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
	enablingLobby := !a.NoLobby && body.UseLobby && !current.UseLobby
	persistLobbyEULA, err := a.checkLobbyEULAOnEnable(r.Context(), enablingLobby, body.AcceptLobbyEULA)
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
	if !a.NoLobby {
		if err := a.syncLobbyServer(r.Context(), body.UseLobby); err != nil {
			writeError(w, r, err)
			return
		}
	}
	raw, _ := json.Marshal(body.entryPolicy)
	if err = a.Repo.CompareAndSetSetting(r.Context(), entryPolicyKey, expected, raw); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.audit(r, "platform.entry_policy", "platform")
	a.handleGetEntryPolicy(w, r)
}
