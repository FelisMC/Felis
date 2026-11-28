import type { RuntimeConfig } from "./config";
import type { PlatformFeaturesSettings, PlatformMode } from "./types";

export const LobbyState = {
  NotInstalled: "not_installed",
  Disabled: "disabled",
  Enabled: "enabled",
} as const;
export type LobbyState = (typeof LobbyState)[keyof typeof LobbyState];

export const SystemSpace = {
  Login: "login",
  Lobby: "lobby",
} as const;
export type SystemSpace = (typeof SystemSpace)[keyof typeof SystemSpace];

export const PlatformModes = {
  Team: "team",
  Community: "community",
} as const;

export interface PlatformCapabilities {
  mode: PlatformMode;
  isTeamMode: boolean;
  isCommunityMode: boolean;
  lobby: LobbyState;
  lobbyInstalled: boolean;
  lobbyEnabled: boolean;
  customImages: boolean;
  allowSubmissions: boolean;
  requireAccountLink: boolean;
  nano: boolean;
  loaded: boolean;
}

export function resolvePlatformCapabilities(
  config: RuntimeConfig | null,
  features: PlatformFeaturesSettings,
  loaded: boolean,
): PlatformCapabilities {
  const nano = config?.nano === true;
  const lobbyInstalled = config?.noLobby === true ? false : loaded ? features.lobbyAvailable : true;
  const lobby: LobbyState = !lobbyInstalled
    ? LobbyState.NotInstalled
    : features.useLobby
      ? LobbyState.Enabled
      : LobbyState.Disabled;
  const mode: PlatformMode = features.mode === PlatformModes.Community ? PlatformModes.Community : PlatformModes.Team;
  const customImages = features.customImages === true;
  return {
    mode,
    isTeamMode: mode === PlatformModes.Team,
    isCommunityMode: mode === PlatformModes.Community,
    lobby,
    lobbyInstalled,
    lobbyEnabled: lobby === LobbyState.Enabled,
    customImages,
    allowSubmissions: customImages && features.allowSubmissions === true,
    requireAccountLink: features.requireAccountLink === true,
    nano,
    loaded,
  };
}

export function isSystemServer(name: string): name is SystemSpace {
  return name === SystemSpace.Login || name === SystemSpace.Lobby;
}

export function isDisabledLobbyServer(name: string, caps: PlatformCapabilities): boolean {
  return name === SystemSpace.Lobby && !caps.lobbyEnabled;
}

export function resolveLobbySpace(requested: string | null, caps: PlatformCapabilities): SystemSpace {
  return requested === SystemSpace.Lobby && caps.lobbyEnabled ? SystemSpace.Lobby : SystemSpace.Login;
}

export function normalizeFeaturesDraft(draft: PlatformFeaturesSettings): PlatformFeaturesSettings {
  return draft.customImages ? draft : { ...draft, allowSubmissions: false };
}

export function entryWaitingHintKey(opts: {
  requireAccountLink: boolean;
  lobbyInstalled: boolean;
  useLobby: boolean;
}): string {
  if (!opts.requireAccountLink) return "entry_wake_hint";
  if (!opts.lobbyInstalled) return "entry_web_wait_no_lobby";
  return opts.useLobby ? "entry_web_wait" : "entry_web_wait_lobby_off";
}

export function entryComponentsHintKey(opts: { lobbyInstalled: boolean; useLobby: boolean }): string {
  if (!opts.lobbyInstalled) return "entry_components_no_lobby";
  return opts.useLobby ? "entry_components" : "entry_components_lobby_off";
}
