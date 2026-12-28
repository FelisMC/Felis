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
  configLoaded: boolean;
  configFallback: boolean;
  distributed: boolean | null;
  isDistributed: boolean;
  controllerHA: boolean;
  loaded: boolean;
}

export function isDistributedConfig(config: RuntimeConfig | null): boolean {
  return config?.distributed === true && config.fallback !== true;
}

function resolveLobbyState(lobbyInstalled: boolean, useLobby: boolean): LobbyState {
  if (!lobbyInstalled) return LobbyState.NotInstalled;
  return useLobby ? LobbyState.Enabled : LobbyState.Disabled;
}

function resolveLobbyInstalled(noLobby: boolean | undefined, featuresLoaded: boolean, available: boolean): boolean {
  if (noLobby === true) return false;
  if (featuresLoaded) return available;
  return true;
}

export function resolvePlatformCapabilities(
  config: RuntimeConfig | null,
  features: PlatformFeaturesSettings,
  loaded: boolean,
): PlatformCapabilities {
  const configLoaded = config !== null;
  const configFallback = config?.fallback === true;
  const distributed = !config || configFallback ? null : config.distributed === true;
  const isDistributed = distributed === true;
  const controllerHA = config?.controllerHA === true;
  const nano = config?.nano === true;
  const lobbyInstalled = resolveLobbyInstalled(config?.noLobby, loaded, features.lobbyAvailable);
  const lobby = resolveLobbyState(lobbyInstalled, features.useLobby);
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
    configLoaded,
    configFallback,
    distributed,
    isDistributed,
    controllerHA,
    loaded,
  };
}

export function isSystemServer(name: string): name is SystemSpace {
  return name === SystemSpace.Login || name === SystemSpace.Lobby;
}

export function isDisabledLobbyServer(name: string, caps: PlatformCapabilities): boolean {
  return name === SystemSpace.Lobby && caps.loaded && !caps.lobbyEnabled;
}

export function resolveLobbySpace(requested: string | null, caps: PlatformCapabilities): SystemSpace {
  return requested === SystemSpace.Lobby && caps.lobbyEnabled ? SystemSpace.Lobby : SystemSpace.Login;
}

/** loginFlowKey says when players pass through the login space. */
export function loginFlowKey(caps: Pick<PlatformCapabilities, "requireAccountLink" | "lobbyEnabled">): string {
  const flow = caps.requireAccountLink ? "login_flow_linked" : "login_flow_direct";
  return caps.lobbyEnabled ? `${flow}_lobby` : flow;
}

export function normalizeFeaturesDraft(draft: PlatformFeaturesSettings): PlatformFeaturesSettings {
  return draft.customImages ? draft : { ...draft, allowSubmissions: false };
}

export function lobbyEulaRequired(saved: PlatformFeaturesSettings | null, draft: PlatformFeaturesSettings): boolean {
  const accepted = saved?.lobbyEulaAccepted ?? saved?.useLobby ?? false;
  return Boolean(saved?.lobbyAvailable && draft.useLobby && !accepted);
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
