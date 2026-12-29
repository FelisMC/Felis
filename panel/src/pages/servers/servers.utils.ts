import { shownPhase } from "@/components/phase.utils";
import type { TagOption } from "@/components/TagFilterPopover";
import { isDisabledLobbyServer, type PlatformCapabilities } from "@/lib/capabilities";
import { AccessRoles, ServerPhase } from "@/lib/domain";
import { matchScore } from "@/lib/fuzzy";
import { canOperateRole, type EffectiveAccessRole } from "@/lib/ownership";
import type {
  AccessRole,
  AutostartPolicy,
  DesiredState,
  FleetServer,
  MyServerView,
  Phase,
  RetireState,
  ServerDiskUsage,
  ServerEntry,
} from "@/lib/types";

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
  disk?: ServerDiskUsage;
  cpu?: string;
  memory?: string;
  cpuMilli?: number;
  memoryBytes?: number;
  nodeName?: string;
  name: string;
  subdomain: string;
  entry?: ServerEntry;
  displayName?: string;
  phase: Phase;
  ready: boolean;
  desiredState?: DesiredState;
  autostartPolicy?: AutostartPolicy;
  playersOnline: number;
  playersMax: number;
  playerCountUnknown?: boolean;
  stopsInSeconds?: number;
  restartsInSeconds?: number;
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
  removalAt?: string;
}

const labelOrder = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

export function isClaimable(server: Pick<UnifiedServer, "claimable" | "owned" | "protected">): boolean {
  return Boolean(server.claimable && !server.owned && !server.protected);
}

export function isLive(phase: Phase): boolean {
  return phase === ServerPhase.Running || phase === ServerPhase.Starting || phase === ServerPhase.Stopping;
}

export function playersKnown(s: Pick<UnifiedServer, "phase" | "playerCountUnknown">): boolean {
  return isLive(s.phase) && !s.playerCountUnknown;
}

export function savedPageSize(): number {
  try {
    const saved = Number(window.localStorage.getItem(PAGE_SIZE_KEY));
    return PAGE_SIZES.find((size) => size === saved) ?? PAGE_SIZES[0];
  } catch {
    return PAGE_SIZES[0];
  }
}

/** ownedNames is equal for two lists as long as the caller owns the same servers in both. */
export function ownedNames(servers: readonly MyServerView[]): string {
  return servers
    .filter((s) => s.owned)
    .map((s) => s.name)
    .sort()
    .join(" ");
}

function byName(a: UnifiedServer, b: UnifiedServer): number {
  const cmp = labelOrder.compare(a.displayName || a.name, b.displayName || b.name);
  if (cmp !== 0) return cmp;
  if (a.name < b.name) return -1;
  if (a.name > b.name) return 1;
  return 0;
}

// Use name as a stable tiebreaker between periodic list refreshes.
function compareBy(key: SortKey): (a: UnifiedServer, b: UnifiedServer) => number {
  switch (key) {
    case "status":
      return (a, b) => PHASES.indexOf(shownPhase(a)) - PHASES.indexOf(shownPhase(b)) || byName(a, b);
    case "players":
      return (a, b) => b.playersOnline - a.playersOnline || byName(a, b);
    default:
      return byName;
  }
}

export function rowAccessRole(s: Pick<UnifiedServer, "accessRole" | "owned">, isAdmin: boolean): EffectiveAccessRole {
  if (s.accessRole) return s.accessRole;
  if (isAdmin) return AccessRoles.Admin;
  return s.owned ? AccessRoles.Owner : AccessRoles.None;
}

// Platform services have their own controls; everything else requires operator or higher access.
export function selectable(s: UnifiedServer, isAdmin: boolean): boolean {
  return !s.system && canOperateRole(rowAccessRole(s, isAdmin));
}

function toBaseServer(
  s: FleetServer | MyServerView,
  phase: Phase,
  ready: boolean,
): UnifiedServer {
  return {
    cpu: s.cpu,
    memory: s.memory,
    cpuMilli: s.cpuMilli,
    memoryBytes: s.memoryBytes,
    name: s.name,
    displayName: s.displayName,
    subdomain: s.subdomain,
    entry: s.entry,
    phase,
    ready,
    desiredState: s.desiredState,
    diskFull: s.diskFull,
    disk: s.disk,
    autostartPolicy: s.autostartPolicy,
    playersOnline: s.playersOnline,
    playersMax: s.playersMax,
    playerCountUnknown: s.playerCountUnknown,
    stopsInSeconds: s.stopsInSeconds,
    restartsInSeconds: s.restartsInSeconds,
    autoRestarts: s.autoRestarts,
    startGaveUp: s.startGaveUp,
    claimable: s.claimable,
    owned: s.owned,
    retiring: s.retiring,
    tags: s.tags,
    protected: s.protected,
    accessRole: s.accessRole,
  };
}

export type ServerList =
  | { kind: "fleet"; servers: FleetServer[] }
  | { kind: "mine"; servers: MyServerView[] };

function fromFleet(s: FleetServer): UnifiedServer {
  return {
    ...toBaseServer(s, s.phase, s.ready),
    nodeName: s.nodeName,
    owner: s.owner,
    endpointAddress: s.endpointAddress,
    ownerUnknown: s.ownerUnknown,
    system: s.system,
    removalAt: s.removalAt,
  };
}

function fromMine(s: MyServerView, mineLabel: string): UnifiedServer {
  return {
    ...toBaseServer(s, s.phase ?? ServerPhase.Unknown, s.phase === ServerPhase.Running),
    owner: s.owned ? mineLabel : undefined,
    removalAt: s.removalAt,
  };
}

export function toUnifiedServers(
  list: ServerList | null,
  caps: PlatformCapabilities,
  mineLabel: string,
): UnifiedServer[] {
  if (!list) return [];
  const servers = list.kind === "fleet" ? list.servers.map(fromFleet) : list.servers.map((s) => fromMine(s, mineLabel));
  return servers.filter((s) => !isDisabledLobbyServer(s.name, caps));
}

export function collectAvailableTags(servers: UnifiedServer[]): TagOption[] {
  const map = new Map<string, TagOption>();
  for (const s of servers) {
    const seen = new Set<string>();
    for (const tag of s.tags ?? []) {
      const key = tag.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      const existing = map.get(key);
      if (existing) existing.count += 1;
      else map.set(key, { key, label: tag, count: 1 });
    }
  }
  return [...map.values()].sort((a, b) => labelOrder.compare(a.label, b.label));
}

export interface FleetStats {
  counts: Record<Phase, number>;
  playersOnline: number;
  playersMax: number;
  total: number;
}

export function computeFleetStats(
  servers: readonly Pick<UnifiedServer, "phase" | "desiredState" | "playersOnline" | "playersMax" | "playerCountUnknown">[],
): FleetStats {
  const counts: Record<Phase, number> = {
    Running: 0,
    Starting: 0,
    Stopping: 0,
    Stopped: 0,
    Failed: 0,
    Unknown: 0,
    Hibernating: 0,
    Hibernated: 0,
  };
  let playersOnline = 0;
  let playersMax = 0;
  for (const s of servers) {
    counts[shownPhase(s)]++;
    if (s.playerCountUnknown) continue;
    playersOnline += s.playersOnline;
    playersMax += s.playersMax;
  }
  return { counts, playersOnline, playersMax, total: servers.length };
}

/** ListView is what the server list keeps in the page address. */
export interface ListView {
  query: string;
  phase: Phase | "all";
  sort: SortKey;
  page: number;
  /** Lower-case tag keys: the same tag in another letter case is one filter. */
  tags: string[];
}

export function readListView(params: URLSearchParams): ListView {
  const page = Number(params.get("page"));
  return {
    query: params.get("q") ?? "",
    phase: PHASES.find((phase) => phase === params.get("phase")) ?? "all",
    sort: SORT_KEYS.find((key) => key === params.get("sort")) ?? "name",
    page: Number.isSafeInteger(page) && page > 0 ? page : 1,
    tags: params.getAll("tag").map((tag) => tag.toLowerCase()),
  };
}

/** changeListView applies one change, leaves defaults out of the address and returns to the first page unless told otherwise. */
export function changeListView(params: URLSearchParams, change: Partial<ListView>): URLSearchParams {
  const view = { ...readListView(params), page: 1, ...change };
  const next = new URLSearchParams();
  if (view.query) next.set("q", view.query);
  if (view.phase !== "all") next.set("phase", view.phase);
  if (view.sort !== "name") next.set("sort", view.sort);
  if (view.page > 1) next.set("page", String(view.page));
  for (const tag of view.tags) next.append("tag", tag);
  return next;
}

/** searchTerms cuts the root domain and port off a full join address, because rows are matched by subdomain. */
function searchTerms(query: string, rootDomain: string): string[] {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const root = rootDomain.trim().toLowerCase().replace(/\.$/, "");
  if (!root) return terms;
  return terms.map((term) => {
    const host = term.replace(/:\d+$/, "");
    return host.endsWith(`.${root}`) ? host.slice(0, -root.length - 1) : term;
  });
}

export function filterAndSortServers(
  servers: UnifiedServer[],
  query: string,
  rootDomain: string,
  phaseFilter: Phase | "all",
  activeTags: string[],
  sort: SortKey,
): UnifiedServer[] {
  const terms = searchTerms(query, rootDomain);
  const rowOk = (s: UnifiedServer) =>
    (phaseFilter === "all" || shownPhase(s) === phaseFilter) &&
    activeTags.every((key) => s.tags?.some((tag) => tag.toLowerCase() === key));
  const order = compareBy(sort);
  if (terms.length === 0) return servers.filter(rowOk).sort(order);
  const scored: { s: UnifiedServer; score: number }[] = [];
  for (const s of servers) {
    if (!rowOk(s)) continue;
    const score = matchScore([s.name, s.displayName ?? "", s.subdomain, s.owner ?? ""], terms);
    if (score >= 0) scored.push({ s, score });
  }
  // A search leads with the best match; the picked order ranks equal matches.
  scored.sort((a, b) => b.score - a.score || order(a.s, b.s));
  return scored.map((x) => x.s);
}
