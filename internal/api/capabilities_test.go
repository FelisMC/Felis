package api

import (
	"errors"
	"testing"
)

func TestNormalizePlatformFeatures(t *testing.T) {
	cases := []struct {
		name string
		in   platformFeatures
		want platformFeatures
	}{
		{
			name: "invalid mode defaults to team and drops submissions without custom images",
			in:   platformFeatures{Mode: "invalid", CustomImages: false, AllowSubmissions: true},
			want: platformFeatures{Mode: ModeTeam, CustomImages: false, AllowSubmissions: false},
		},
		{
			name: "preserves submissions when custom images are enabled",
			in:   platformFeatures{Mode: ModeCommunity, CustomImages: true, AllowSubmissions: true},
			want: platformFeatures{Mode: ModeCommunity, CustomImages: true, AllowSubmissions: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizePlatformFeatures(tc.in)
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestResolvePlatformCapabilities(t *testing.T) {
	cases := []struct {
		name           string
		noLobby, nano  bool
		features       platformFeatures
		entry          entryPolicy
		wantLobby      LobbyState
		wantLobbyOn    bool
		wantInstalled  bool
		wantLobbyStart error
		wantLobbyShown bool
	}{
		{
			name:           "not installed overrides useLobby",
			noLobby:        true,
			features:       platformFeatures{Mode: ModeCommunity},
			entry:          entryPolicy{UseLobby: true},
			wantLobby:      LobbyNotInstalled,
			wantLobbyOn:    false,
			wantInstalled:  false,
			wantLobbyStart: errLobbyDisabled,
			wantLobbyShown: false,
		},
		{
			name:           "installed but disabled",
			features:       platformFeatures{Mode: ModeTeam, CustomImages: false, AllowSubmissions: true},
			entry:          entryPolicy{UseLobby: false},
			wantLobby:      LobbyDisabled,
			wantLobbyOn:    false,
			wantInstalled:  true,
			wantLobbyStart: errLobbyDisabled,
			wantLobbyShown: false,
		},
		{
			name:           "installed and enabled",
			nano:           true,
			features:       platformFeatures{Mode: ModeCommunity, CustomImages: true, AllowSubmissions: true},
			entry:          entryPolicy{UseLobby: true, RequireAccountLink: true},
			wantLobby:      LobbyEnabled,
			wantLobbyOn:    true,
			wantInstalled:  true,
			wantLobbyStart: nil,
			wantLobbyShown: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caps := resolvePlatformCapabilities(tc.noLobby, tc.nano, tc.features, tc.entry)
			if caps.Lobby != tc.wantLobby {
				t.Fatalf("Lobby = %q, want %q", caps.Lobby, tc.wantLobby)
			}
			if caps.LobbyEnabled() != tc.wantLobbyOn {
				t.Fatalf("LobbyEnabled = %v, want %v", caps.LobbyEnabled(), tc.wantLobbyOn)
			}
			if caps.LobbyInstalled() != tc.wantInstalled {
				t.Fatalf("LobbyInstalled = %v, want %v", caps.LobbyInstalled(), tc.wantInstalled)
			}
			if !errors.Is(caps.ServerStartError("lobby"), tc.wantLobbyStart) {
				t.Fatalf("ServerStartError(lobby) = %v, want %v", caps.ServerStartError("lobby"), tc.wantLobbyStart)
			}
			if caps.ServerStartError("survival") != nil {
				t.Fatalf("ServerStartError(survival) = %v, want nil", caps.ServerStartError("survival"))
			}
			if caps.ServerVisibleInLists("lobby") != tc.wantLobbyShown {
				t.Fatalf("ServerVisibleInLists(lobby) = %v, want %v", caps.ServerVisibleInLists("lobby"), tc.wantLobbyShown)
			}
			if !caps.ServerVisibleInLists("login") || !caps.ServerVisibleInLists("survival") {
				t.Fatal("non-lobby servers must stay visible")
			}
		})
	}
}
