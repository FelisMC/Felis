import { shownPhase } from "@/components/PhaseBadge";
import { AccessRoles, ServerPhase } from "@/lib/domain";
import { canOperateRole, type EffectiveAccessRole } from "@/lib/ownership";
import type { AccessRole, AutostartPolicy, DesiredState, Phase, RetireState } from "@/lib/types";

export const PHASES: Phase[] = [
  ServerPhase.Running,
  ServerPhase.Starting,
  ServerPhase.Stopping,
  ServerPhase.Failed,
  ServerPhase.Hibernating,
  ServerPhase.Hibernated,
  ServerPhase.Stopped,
  ServerPhase.Unknown,
];

export const POLICY_KEY: Record<AutostartPolicy, string> = {
  ownerOnly: "policy_owneronly",
  public: "policy_public",
  allowlist: "policy_allowlist",
};

export const PAGE_SIZES = [10, 20, 50, 100];
export const PAGE_SIZE_KEY = "felis-servers-page-size";

export type SortKey = "name" | "status" | "players";

export const SORT_KEYS: SortKey[] = ["name", "status", "players"];

export const SORT_LABEL: Record<SortKey, string> = {
  name: "fleet_sort_name",
  status: "fleet_sort_status",
  players: "fleet_sort_players",
};

export interface UnifiedServer {
  diskFull?: boolean;
  cpu?: string;
  memory?: string;
  cpuMilli?: number;
  memoryBytes?: number;
  nodeName?: string;
  name: string;
  subdomain: string;
  displayName?: string;
  phase: Phase;
  ready: boolean;
  desiredState?: DesiredState;
  autostartPolicy?: AutostartPolicy;
  playersOnline: number;
  playersMax: number;
  playerCountUnknown?: boolean;
  autoRestarts?: number;
  startGaveUp?: boolean;
  owner?: string;
  endpointAddress?: string | null;
  claimable?: boolean;
  owned?: boolean;
  ownerUnknown?: boolean;
  system?: boolean;
  retiring?: RetireState;
  tags?: string[];
  protected?: boolean;
  accessRole?: AccessRole;
}

export const labelOrder = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

export function isLive(phase: Phase): boolean {
  return phase === ServerPhase.Running || phase === ServerPhase.Starting || phase === ServerPhase.Stopping;
}

export function policyLabelKey(policy: AutostartPolicy, teamMode: boolean): string {
  if (policy === "ownerOnly" && teamMode) return "policy_manual";
  return POLICY_KEY[policy];
}

export function savedPageSize(): number {
  try {
    const saved = Number(window.localStorage.getItem(PAGE_SIZE_KEY));
    return PAGE_SIZES.find((size) => size === saved) ?? PAGE_SIZES[0];
  } catch {
    return PAGE_SIZES[0];
  }
}

export function byName(a: UnifiedServer, b: UnifiedServer): number {
  const cmp = labelOrder.compare(a.displayName || a.name, b.displayName || b.name);
  if (cmp !== 0) return cmp;
  if (a.name < b.name) return -1;
  if (a.name > b.name) return 1;
  return 0;
}

// Use name as a stable tiebreaker between periodic list refreshes.
export function compareBy(key: SortKey): (a: UnifiedServer, b: UnifiedServer) => number {
  switch (key) {
    case "status":
      return (a, b) => PHASES.indexOf(shownPhase(a)) - PHASES.indexOf(shownPhase(b)) || byName(a, b);
    case "players":
      return (a, b) => b.playersOnline - a.playersOnline || byName(a, b);
    default:
      return byName;
  }
}

export function rowAccessRole(s: UnifiedServer, isAdmin: boolean): EffectiveAccessRole {
  if (s.accessRole) return s.accessRole;
  if (isAdmin) return AccessRoles.Admin;
  return s.owned ? AccessRoles.Owner : AccessRoles.None;
}

// Platform services have their own controls; everything else requires operator or higher access.
export function selectable(s: UnifiedServer, isAdmin: boolean): boolean {
  return !s.system && canOperateRole(rowAccessRole(s, isAdmin));
}
