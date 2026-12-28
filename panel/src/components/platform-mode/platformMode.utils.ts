import type { FleetServer, PlatformFeaturesSettings } from "@/lib/types";

/** The change a save has to explain first; a mode switch also covers the lobby. */
export type FeaturesConfirmation = "mode" | "lobby";

export function turnsLobbyOff(saved: PlatformFeaturesSettings | null, draft: PlatformFeaturesSettings): boolean {
  return saved !== null && saved.useLobby && !draft.useLobby;
}

export function neededConfirmation(
  saved: PlatformFeaturesSettings | null,
  draft: PlatformFeaturesSettings,
): FeaturesConfirmation | null {
  if (saved !== null && draft.mode !== saved.mode) return "mode";
  return turnsLobbyOff(saved, draft) ? "lobby" : null;
}

/** countOpenToClaims counts the servers that players may claim in community mode; null when the owners could not be read. */
export function countOpenToClaims(fleet: FleetServer[]): number | null {
  if (fleet.some((s) => s.ownerUnknown)) return null;
  return fleet.filter((s) => !s.system && !s.owner && !s.protected && !s.retiring).length;
}
