import type { FleetServer } from "@/lib/types";

/** countOpenToClaims counts the servers that players may claim in community mode; null when the owners could not be read. */
export function countOpenToClaims(fleet: FleetServer[]): number | null {
  if (fleet.some((s) => s.ownerUnknown)) return null;
  return fleet.filter((s) => !s.system && !s.owner && !s.protected && !s.retiring).length;
}
