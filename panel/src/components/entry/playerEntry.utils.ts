import { SystemSpace } from "@/lib/capabilities";
import { EntryModes, OfflineActions } from "@/lib/domain";
import type { EntryPolicySettings } from "@/lib/types";

export const OFFLINE_ACTIONS = [
  OfflineActions.Wake,
  OfflineActions.Fallback,
  OfflineActions.Disconnect,
] as const;

export const INITIAL_ENTRY_POLICY: EntryPolicySettings = {
  useLobby: true,
  mode: EntryModes.Domain,
  defaultServer: "",
  requireAccountLink: true,
  offlineAction: OfflineActions.Wake,
  waitingSpace: SystemSpace.Lobby,
  fallbackServer: "",
  revision: "",
};

export function applyLobbyAvailability(draft: EntryPolicySettings, useLobby: boolean): EntryPolicySettings {
  if (draft.useLobby === useLobby) return draft;
  if (!useLobby) {
    return {
      ...draft,
      useLobby: false,
      mode: draft.mode === EntryModes.Lobby ? EntryModes.Domain : draft.mode,
      waitingSpace: SystemSpace.Login,
    };
  }
  return {
    ...draft,
    useLobby: true,
    waitingSpace: draft.requireAccountLink ? SystemSpace.Lobby : draft.waitingSpace,
  };
}

export function nextRadioIndex(key: string, current: number, total: number): number | null {
  if (key === "Home") return 0;
  if (key === "End") return total - 1;
  if (key === "ArrowLeft" || key === "ArrowUp") return (current - 1 + total) % total;
  if (key === "ArrowRight" || key === "ArrowDown") return (current + 1) % total;
  return null;
}

export function modeChangePatch(mode: EntryPolicySettings["mode"]): Partial<EntryPolicySettings> {
  if (mode === EntryModes.Lobby) {
    return { mode, defaultServer: "" };
  }
  if (mode === EntryModes.Direct) {
    return {
      mode,
      requireAccountLink: false,
      offlineAction: OfflineActions.Disconnect,
      waitingSpace: SystemSpace.Login,
      fallbackServer: "",
    };
  }
  return { mode };
}

export function previewTargetLabel(draft: EntryPolicySettings, t: (key: string) => string): string {
  if (draft.mode === EntryModes.Lobby) return t("entry_lobby");
  if (draft.mode === EntryModes.Domain) return t("entry_domain_target");
  return draft.defaultServer || t("entry_select_server");
}

export function defaultServerHintKey(mode: EntryPolicySettings["mode"], effectiveNoLobby: boolean): string {
  if (mode === EntryModes.Direct) return "entry_main_hint";
  return effectiveNoLobby ? "entry_default_hint_no_lobby" : "entry_default_hint";
}
