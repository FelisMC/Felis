package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
)

const (
	ModeTeam             = "team"
	ModeCommunity        = "community"
	platformFeaturesKey  = "platform_features"
	lobbyEULAAcceptedKey = "lobby_eula_accepted"
)

type platformFeatures struct {
	Mode             string `json:"mode"`
	CustomImages     bool   `json:"customImages"`
	AllowSubmissions bool   `json:"allowSubmissions"`
}

type platformFeaturesView struct {
	Mode               string `json:"mode"`
	LobbyAvailable     bool   `json:"lobbyAvailable"`
	UseLobby           bool   `json:"useLobby"`
	LobbyEntry         bool   `json:"lobbyEntry"`
	LobbyEULAAccepted  bool   `json:"lobbyEulaAccepted"`
	RequireAccountLink bool   `json:"requireAccountLink"`
	CustomImages       bool   `json:"customImages"`
	AllowSubmissions   bool   `json:"allowSubmissions"`
	// BuildToolsDelayed answers a save that enabled custom images but could not start the copy of the build tools.
	BuildToolsDelayed bool   `json:"buildToolsDelayed,omitempty"`
	Revision          string `json:"revision"`
}

type setFeaturesRequest struct {
	Mode                   string `json:"mode"`
	UseLobby               *bool  `json:"useLobby,omitempty"`
	AcceptLobbyEULA        bool   `json:"acceptLobbyEula,omitempty"`
	CustomImages           *bool  `json:"customImages"`
	AllowSubmissions       *bool  `json:"allowSubmissions"`
	SyncRequireAccountLink bool   `json:"syncRequireAccountLink,omitempty"`
	Revision               string `json:"revision"`
}

var (
	errFeatureDisabled   = newError(http.StatusForbidden, "feature_disabled", "this feature is disabled in the current platform mode")
	errTeamModeOnly      = newError(http.StatusForbidden, "team_mode_staff_only", "the panel is restricted to staff and server collaborators in team mode")
	errLobbyEULARequired = newError(http.StatusBadRequest, "eula_required", "the dedicated lobby server runs Paper under the Minecraft EULA; accept it to continue (https://aka.ms/MinecraftEULA)")
)

func validPlatformMode(mode string) bool {
	return mode == ModeTeam || mode == ModeCommunity
}

func defaultPlatformFeatures(mode string, customImages, allowSubmissions bool) platformFeatures {
	return normalizePlatformFeatures(platformFeatures{
		Mode:             mode,
		CustomImages:     customImages,
		AllowSubmissions: allowSubmissions,
	})
}

func featuresRevision(f platformFeatures, useLobby, requireAccountLink bool) string {
	return revisionOf(struct {
		Mode               string `json:"mode"`
		CustomImages       bool   `json:"customImages"`
		AllowSubmissions   bool   `json:"allowSubmissions"`
		UseLobby           bool   `json:"useLobby"`
		RequireAccountLink bool   `json:"requireAccountLink"`
	}{
		Mode:               f.Mode,
		CustomImages:       f.CustomImages,
		AllowSubmissions:   f.AllowSubmissions,
		UseLobby:           useLobby,
		RequireAccountLink: requireAccountLink,
	})
}

// forFeatures applies the lobby choice and, with syncRequireAccountLink, the account linking that fits the mode.
func (p entryPolicy) forFeatures(noLobby bool, body setFeaturesRequest) entryPolicy {
	if body.UseLobby != nil {
		p.UseLobby = *body.UseLobby
	}
	if body.SyncRequireAccountLink {
		p.RequireAccountLink = body.Mode == ModeCommunity
	}
	if noLobby || !p.UseLobby {
		return p.withoutLobby()
	}
	if p.RequireAccountLink {
		p.WaitingSpace = string(WaitingSpaceLobby)
	}
	return p
}

func (a *API) readStoredFeatures(ctx context.Context) (platformFeatures, []byte, error) {
	def := defaultPlatformFeatures(a.DefaultMode, a.CustomImagesByDefault, a.AllowSubmissionsDefault)
	raw, err := a.Repo.GetSetting(ctx, platformFeaturesKey)
	if errors.Is(err, ErrNotFound) {
		return def, nil, nil
	}
	if err != nil {
		return def, nil, err
	}
	f := def
	if err := json.Unmarshal(raw, &f); err != nil {
		return def, nil, err
	}
	if !validPlatformMode(f.Mode) {
		return def, nil, errors.New("invalid platform mode")
	}
	return f, raw, nil
}

func (a *API) readFeaturesView(ctx context.Context) (platformFeaturesView, platformFeatures, []byte, entryPolicyView, []byte, error) {
	f, rawFeatures, err := a.readStoredFeatures(ctx)
	if err != nil {
		return platformFeaturesView{}, f, nil, entryPolicyView{}, nil, err
	}
	ep, rawEntry, err := a.readEntryPolicyForMode(ctx, f.Mode == ModeTeam)
	if err != nil {
		return platformFeaturesView{}, f, nil, ep, nil, err
	}
	caps := resolvePlatformCapabilities(a.NoLobby, a.Nano, f, ep.entryPolicy)
	eulaAccepted, err := a.isLobbyEULAAccepted(ctx, caps.LobbyEnabled())
	if err != nil {
		return platformFeaturesView{}, f, nil, ep, nil, err
	}
	view := platformFeaturesView{
		Mode:               caps.Mode,
		LobbyAvailable:     caps.LobbyInstalled(),
		UseLobby:           caps.LobbyEnabled(),
		LobbyEntry:         ep.leadsToLobby(),
		LobbyEULAAccepted:  eulaAccepted,
		RequireAccountLink: caps.RequireAccountLink,
		CustomImages:       caps.CustomImages,
		AllowSubmissions:   caps.AllowSubmissions,
		Revision:           featuresRevision(f, caps.LobbyEnabled(), caps.RequireAccountLink),
	}
	return view, f, rawFeatures, ep, rawEntry, nil
}

func (a *API) isLobbyEULAAccepted(ctx context.Context, currentUseLobby bool) (bool, error) {
	if a.LobbyEULAAccepted || !a.LobbyDisabledByDefault || currentUseLobby {
		return true, nil
	}
	raw, err := a.Repo.GetSetting(ctx, lobbyEULAAcceptedKey)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return string(raw) == "true", nil
}

func (a *API) checkLobbyEULAOnEnable(ctx context.Context, enabling, accept bool) (bool, error) {
	if !enabling {
		return false, nil
	}
	accepted, err := a.isLobbyEULAAccepted(ctx, false)
	if err != nil || accepted {
		return false, err
	}
	if !accept {
		return false, errLobbyEULARequired
	}
	return true, nil
}

func (a *API) effectiveMode(ctx context.Context) (string, error) {
	f, _, err := a.readStoredFeatures(ctx)
	if err != nil {
		return "", err
	}
	return f.Mode, nil
}

func (a *API) panelPortalAllowed(ctx context.Context, userID, role string) (bool, error) {
	if a.Nano || staffRole(role) {
		return true, nil
	}
	mode, err := a.effectiveMode(ctx)
	if err != nil {
		return false, err
	}
	if mode != ModeTeam {
		return true, nil
	}
	return a.userHasCollaboratorAccess(ctx, userID)
}

func (a *API) userHasCollaboratorAccess(ctx context.Context, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	return a.Repo.HasAnyCollaboratorAccess(ctx, userID)
}

func (a *API) requireCommunityMode(w http.ResponseWriter, r *http.Request) bool {
	mode, err := a.effectiveMode(r.Context())
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if mode != ModeCommunity {
		writeError(w, r, errFeatureDisabled)
		return false
	}
	return true
}

func (a *API) requireCustomImages(w http.ResponseWriter, r *http.Request) bool {
	f, _, err := a.readStoredFeatures(r.Context())
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if !f.CustomImages {
		writeError(w, r, errFeatureDisabled)
		return false
	}
	return true
}

// requireSubmissionsAllowed lets administrators submit even while member submissions are off.
func (a *API) requireSubmissionsAllowed(w http.ResponseWriter, r *http.Request) bool {
	f, _, err := a.readStoredFeatures(r.Context())
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if !f.CustomImages || (!f.AllowSubmissions && !principalFromContext(r.Context()).IsAdmin()) {
		writeError(w, r, errFeatureDisabled)
		return false
	}
	return true
}

func (a *API) handleGetFeatures(w http.ResponseWriter, r *http.Request) {
	view, _, _, _, _, err := a.readFeaturesView(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) handleSetFeatures(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body setFeaturesRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if !validPlatformMode(body.Mode) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "mode must be team or community"))
		return
	}
	if body.CustomImages == nil || body.AllowSubmissions == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "customImages and allowSubmissions are required"))
		return
	}
	if body.UseLobby != nil && *body.UseLobby && a.NoLobby {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "formal lobby is not installed on this host"))
		return
	}
	ctx := r.Context()
	currentView, _, expectedFeatures, currentEntry, expectedEntry, err := a.readFeaturesView(ctx)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Revision != currentView.Revision {
		writeError(w, r, newError(http.StatusConflict, "conflict", "platform features changed; reload before saving"))
		return
	}

	storedEntry := currentEntry.entryPolicy
	if expectedEntry == nil {
		storedEntry = defaultEntryPolicy(a.NoLobby, a.LobbyDisabledByDefault, body.Mode == ModeTeam)
	}
	nextEntry := currentEntry.forFeatures(a.NoLobby, body)
	entryChanged := nextEntry != storedEntry
	if entryChanged && !nextEntry.valid(a.NoLobby) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "resulting entry policy is invalid"))
		return
	}
	lobbyChanged := nextEntry.UseLobby != currentEntry.UseLobby
	persistLobbyEULA, err := a.checkLobbyEULAOnEnable(ctx, lobbyChanged && nextEntry.UseLobby, body.AcceptLobbyEULA)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if persistLobbyEULA {
		if err := a.Repo.SetSetting(ctx, lobbyEULAAcceptedKey, []byte("true")); err != nil {
			writeError(w, r, err)
			return
		}
	}
	var lobbySwitch []byte
	if lobbyChanged {
		if lobbySwitch, err = a.switchLobby(ctx, nextEntry.UseLobby); err != nil {
			writeLookupError(w, r, err)
			return
		}
	}

	nextFeatures := normalizePlatformFeatures(platformFeatures{
		Mode:             body.Mode,
		CustomImages:     *body.CustomImages,
		AllowSubmissions: *body.AllowSubmissions,
	})
	rawFeatures, _ := json.Marshal(nextFeatures)
	changes := []SettingChange{{Key: platformFeaturesKey, Expected: expectedFeatures, Value: rawFeatures}}
	if entryChanged {
		rawEntry, _ := json.Marshal(nextEntry)
		changes = append(changes, SettingChange{Key: entryPolicyKey, Expected: expectedEntry, Value: rawEntry})
	}
	err = a.Repo.CompareAndSetSettings(ctx, changes...)
	a.finishLobbySwitch(ctx, lobbySwitch, err)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.auditDetail(r, "platform.features", "platform", map[string]any{
		"mode":               nextFeatures.Mode,
		"useLobby":           nextEntry.UseLobby,
		"requireAccountLink": nextEntry.RequireAccountLink,
		"customImages":       nextFeatures.CustomImages,
		"allowSubmissions":   nextFeatures.AllowSubmissions,
	})
	savedCtx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	view, _, _, _, _, err := a.readFeaturesView(savedCtx)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if view.CustomImages && !currentView.CustomImages && a.MirrorBuildTools != nil {
		if err := a.MirrorBuildTools(savedCtx); err != nil {
			log.Printf("api: custom images enabled, but the build tools copy did not start; the nightly copy brings them: %v", err)
			view.BuildToolsDelayed = true
		}
	}
	writeJSON(w, http.StatusOK, view)
}
