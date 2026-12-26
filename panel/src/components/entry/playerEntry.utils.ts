import { SystemSpace } from "@/lib/capabilities";
import { EntryModes, OfflineActions } from "@/lib/domain";
import { rebase } from "@/lib/rebase";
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

/** rebaseEntryPolicy keeps the edits on top of the stored policy and adapts them to its lobby and account link rules. */
export function rebaseEntryPolicy(
  edited: EntryPolicySettings,
  saved: EntryPolicySettings,
  stored: EntryPolicySettings,
): EntryPolicySettings {
  const merged = applyLobbyAvailability({ ...rebase(edited, saved, stored), useLobby: saved.useLobby }, stored.useLobby);
  return merged.useLobby && merged.requireAccountLink ? { ...merged, waitingSpace: SystemSpace.Lobby } : merged;
}

export function modeChangePatch(mode: EntryPolicySettings["mode"]): Partial<EntryPolicySettings> {
  return mode === EntryModes.Lobby ? { mode, defaultServer: "" } : { mode };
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
