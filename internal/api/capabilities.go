package api

import (
	"context"
	"net/http"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
)

type LobbyState string

const (
	LobbyNotInstalled LobbyState = "not_installed"
	LobbyDisabled     LobbyState = "disabled"
	LobbyEnabled      LobbyState = "enabled"
)

type EntryMode string

const (
	EntryModeLobby  EntryMode = "lobby"
	EntryModeDirect EntryMode = "direct"
	EntryModeDomain EntryMode = "domain"
)

type OfflineAction string

const (
	OfflineActionWake       OfflineAction = "wake"
	OfflineActionFallback   OfflineAction = "fallback"
	OfflineActionDisconnect OfflineAction = "disconnect"
)

type WaitingSpace string

const (
	WaitingSpaceLogin WaitingSpace = "login"
	WaitingSpaceLobby WaitingSpace = "lobby"
)

var errLobbyDisabled = newError(http.StatusConflict, "lobby_disabled",
	"the formal lobby is disabled in platform settings; enable it before starting")

type PlatformCapabilities struct {
	Mode               string
	Lobby              LobbyState
	CustomImages       bool
	AllowSubmissions   bool
	RequireAccountLink bool
	Nano               bool
}

func normalizePlatformFeatures(f platformFeatures) platformFeatures {
	if !validPlatformMode(f.Mode) {
		f.Mode = ModeTeam
	}
	f.AllowSubmissions = f.CustomImages && f.AllowSubmissions
	return f
}

func resolvePlatformCapabilities(noLobby, nano bool, f platformFeatures, ep entryPolicy) PlatformCapabilities {
	norm := normalizePlatformFeatures(f)
	lobby := LobbyDisabled
	switch {
	case noLobby:
		lobby = LobbyNotInstalled
	case ep.UseLobby:
		lobby = LobbyEnabled
	}
	return PlatformCapabilities{
		Mode:               norm.Mode,
		Lobby:              lobby,
		CustomImages:       norm.CustomImages,
		AllowSubmissions:   norm.AllowSubmissions,
		RequireAccountLink: ep.RequireAccountLink,
		Nano:               nano,
	}
}

func (c PlatformCapabilities) LobbyEnabled() bool   { return c.Lobby == LobbyEnabled }
func (c PlatformCapabilities) LobbyInstalled() bool { return c.Lobby != LobbyNotInstalled }
func (c PlatformCapabilities) CommunityMode() bool  { return c.Mode == ModeCommunity }
func (c PlatformCapabilities) TeamMode() bool       { return c.Mode == ModeTeam }

// ServerStartError refuses waking or restarting the formal lobby while disabled in settings.
func (c PlatformCapabilities) ServerStartError(name string) error {
	if name == naming.SystemLobbyServer && !c.LobbyEnabled() {
		return errLobbyDisabled
	}
	return nil
}

// ServerVisibleInLists omits a disabled lobby server so lists do not expose stale start controls.
func (c PlatformCapabilities) ServerVisibleInLists(name string) bool {
	return name != naming.SystemLobbyServer || c.LobbyEnabled()
}

func serverIsRunning(info ServerInfo) bool {
	return info.Phase == string(v1alpha1.PhaseRunning) &&
		info.DesiredState == string(v1alpha1.DesiredRunning)
}

func serverAcceptsConsole(info ServerInfo) bool {
	if info.DesiredState != string(v1alpha1.DesiredRunning) {
		return false
	}
	return info.Phase == string(v1alpha1.PhaseRunning) ||
		info.Phase == string(v1alpha1.PhaseStarting)
}

func (a *API) readCapabilities(ctx context.Context) (PlatformCapabilities, error) {
	f, _, err := a.readStoredFeatures(ctx)
	if err != nil {
		return PlatformCapabilities{}, err
	}
	ep, _, err := a.readEntryPolicyForMode(ctx, f.Mode == ModeTeam)
	if err != nil {
		return PlatformCapabilities{}, err
	}
	return resolvePlatformCapabilities(a.NoLobby, a.Nano, f, ep.entryPolicy), nil
}

func (a *API) requireServerStartAllowed(w http.ResponseWriter, r *http.Request, name string) bool {
	if name != naming.SystemLobbyServer {
		return true
	}
	caps, err := a.readCapabilities(r.Context())
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if serr := caps.ServerStartError(name); serr != nil {
		writeError(w, r, serr)
		return false
	}
	return true
}
