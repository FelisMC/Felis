import { describe, expect, it } from "vitest";
import type { RuntimeConfig } from "./config";
import type { PlatformFeaturesSettings } from "./types";
import {
  entryComponentsHintKey,
  entryWaitingHintKey,
  isDisabledLobbyServer,
  isSystemServer,
  LobbyState,
  normalizeFeaturesDraft,
  resolveLobbySpace,
  resolvePlatformCapabilities,
  SystemSpace,
} from "./capabilities";

const cfg = (patch: Partial<RuntimeConfig> = {}): RuntimeConfig => ({
  apiBase: "/api/v1",
  rootDomain: "example.test",
  ...patch,
});

const feats = (patch: Partial<PlatformFeaturesSettings> = {}): PlatformFeaturesSettings => ({
  mode: "community",
  useLobby: true,
  lobbyAvailable: true,
  customImages: true,
  allowSubmissions: true,
  requireAccountLink: true,
  revision: "r1",
  ...patch,
});

describe("resolvePlatformCapabilities", () => {
  it("resolves all three lobby states from static config and runtime features", () => {
    const notInstalled = resolvePlatformCapabilities(cfg({ noLobby: true }), feats(), true);
    expect(notInstalled.lobby).toBe(LobbyState.NotInstalled);
    expect(notInstalled.lobbyInstalled).toBe(false);
    expect(notInstalled.lobbyEnabled).toBe(false);

    const disabled = resolvePlatformCapabilities(cfg(), feats({ useLobby: false }), true);
    expect(disabled.lobby).toBe(LobbyState.Disabled);
    expect(disabled.lobbyInstalled).toBe(true);
    expect(disabled.lobbyEnabled).toBe(false);

    const enabled = resolvePlatformCapabilities(cfg(), feats({ useLobby: true }), true);
    expect(enabled.lobby).toBe(LobbyState.Enabled);
    expect(enabled.lobbyInstalled).toBe(true);
    expect(enabled.lobbyEnabled).toBe(true);
  });

  it("normalizes allowSubmissions to false when customImages is disabled", () => {
    const caps = resolvePlatformCapabilities(cfg(), feats({ mode: "team", customImages: false, allowSubmissions: true }), true);
    expect(caps.isTeamMode).toBe(true);
    expect(caps.isCommunityMode).toBe(false);
    expect(caps.customImages).toBe(false);
    expect(caps.allowSubmissions).toBe(false);
  });

  it("resolves distributed, controllerHA, and configFallback flags consistently", () => {
    const unloaded = resolvePlatformCapabilities(null, feats(), false);
    expect(unloaded.configLoaded).toBe(false);
    expect(unloaded.distributed).toBeNull();
    expect(unloaded.isDistributed).toBe(false);

    const fallback = resolvePlatformCapabilities(cfg({ distributed: true, fallback: true }), feats(), true);
    expect(fallback.configLoaded).toBe(true);
    expect(fallback.configFallback).toBe(true);
    expect(fallback.distributed).toBeNull();
    expect(fallback.isDistributed).toBe(false);

    const dist = resolvePlatformCapabilities(cfg({ distributed: true, controllerHA: true }), feats(), true);
    expect(dist.distributed).toBe(true);
    expect(dist.isDistributed).toBe(true);
    expect(dist.controllerHA).toBe(true);
  });
});

describe("capability helpers", () => {
  it("identifies system spaces and disabled lobby servers", () => {
    expect(isSystemServer("login")).toBe(true);
    expect(isSystemServer("lobby")).toBe(true);
    expect(isSystemServer("survival")).toBe(false);

    const off = resolvePlatformCapabilities(cfg(), feats({ useLobby: false }), true);
    const on = resolvePlatformCapabilities(cfg(), feats({ useLobby: true }), true);
    expect(isDisabledLobbyServer("lobby", off)).toBe(true);
    expect(isDisabledLobbyServer("login", off)).toBe(false);
    expect(isDisabledLobbyServer("survival", off)).toBe(false);
    expect(isDisabledLobbyServer("lobby", on)).toBe(false);

    expect(resolveLobbySpace("lobby", off)).toBe(SystemSpace.Login);
    expect(resolveLobbySpace("lobby", on)).toBe(SystemSpace.Lobby);
    expect(resolveLobbySpace(null, on)).toBe(SystemSpace.Login);
  });

  it("normalizes features draft and selects entry policy hint keys", () => {
    expect(normalizeFeaturesDraft(feats({ customImages: false, allowSubmissions: true })).allowSubmissions).toBe(false);
    expect(normalizeFeaturesDraft(feats({ customImages: true, allowSubmissions: true })).allowSubmissions).toBe(true);

    expect(entryWaitingHintKey({ requireAccountLink: false, lobbyInstalled: true, useLobby: true })).toBe("entry_wake_hint");
    expect(entryWaitingHintKey({ requireAccountLink: true, lobbyInstalled: false, useLobby: false })).toBe("entry_web_wait_no_lobby");
    expect(entryWaitingHintKey({ requireAccountLink: true, lobbyInstalled: true, useLobby: false })).toBe("entry_web_wait_lobby_off");
    expect(entryWaitingHintKey({ requireAccountLink: true, lobbyInstalled: true, useLobby: true })).toBe("entry_web_wait");

    expect(entryComponentsHintKey({ lobbyInstalled: false, useLobby: false })).toBe("entry_components_no_lobby");
    expect(entryComponentsHintKey({ lobbyInstalled: true, useLobby: false })).toBe("entry_components_lobby_off");
    expect(entryComponentsHintKey({ lobbyInstalled: true, useLobby: true })).toBe("entry_components");
  });
});
