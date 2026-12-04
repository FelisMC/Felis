import { useCallback, useMemo, useState } from "react";
import { ChevronRight, Loader2, Plus, Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link, useInRouterContext } from "react-router-dom";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { FailoverDialog } from "@/components/FailoverDialog";
import { InlineError } from "@/components/MessageLine";
import { Pagination } from "@/components/Pagination";
import { shownPhase } from "@/components/PhaseBadge";
import { formatBytes, formatRelative } from "@/lib/format";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useConfig, usePolling, useRefreshSignal } from "@/lib/hooks";
import {
  NODE_PAGE_SIZE,
  NODE_SEARCH_THRESHOLD,
  compareNodeServers,
  compareNodesByHealth,
  groupServersByNode,
  isNodeBehind,
  nodeHealthCategory,
  type NodeHealthCategory,
} from "@/lib/nodes";
import { useTier } from "@/lib/tier";
import type { ExecutionNode, FleetServer, HostOverview, NodeFreeMemory, NodeLifecycleAction, NodeUsage } from "@/lib/types";
import { cn } from "@/lib/utils";
import { NodeLoadCell, NodeServerPanel } from "./nodes/NodePanels";
import { MigrationDialog, UnfenceController } from "./nodes/NodeDialogs";

export { MigrationDialog };

type NodeClusterMode = "distributed" | "single" | "unknown";

const NODE_MODE_BADGE: Record<NodeClusterMode, { variant: "muted" | "default"; key: string }> = {
  unknown: { variant: "muted", key: "admin:platform_distribution_unknown" },
  distributed: { variant: "default", key: "admin:platform_distribution_enabled" },
  single: { variant: "muted", key: "admin:platform_distribution_disabled" },
};

const NODE_ROLE_KEY = {
  controller: "nodes_role_controller",
  worker: "nodes_role_worker",
} as const;

function resolveNodeMode(distributed: boolean | null | undefined): NodeClusterMode {
  if (distributed === null) return "unknown";
  if (distributed === false) return "single";
  return "distributed";
}

function formatNodeVersion(k3sVersion?: string, felisVersion?: string): string {
  if (k3sVersion) return `k3s ${k3sVersion}`;
  if (felisVersion) return `Felis ${felisVersion}`;
  return "";
}

const NODE_ROW_GRID =
  "md:grid md:grid-cols-[minmax(13rem,2.1fr)_minmax(10rem,1.35fr)_minmax(10.5rem,1.3fr)_minmax(6.5rem,0.85fr)_minmax(7.5rem,auto)] md:items-center md:gap-3";

const HEALTH_DOT_CLASS: Record<NodeHealthCategory, string> = {
  offline: "bg-destructive",
  attention: "bg-amber-500",
  fenced: "bg-muted-foreground/70",
  online: "bg-primary",
};

type NodeFilterValue = "all" | NodeHealthCategory;

export interface DistributedNodesProps {
  /** Override deployment mode; undefined assumes an active distributed view (e.g. /servers and standalone tests). */
  distributed?: boolean | null;
  controllerHA?: boolean;
  /** Render platform deployment mode badges, /servers link, and node action shortcut in card header. */
  showModeHeader?: boolean;
  hostOverview?: HostOverview | null;
  /** Reuse parent fleet fetch when rendered inside ServersPage. */
  servers?: FleetServer[];
  onSelectAction?: (action: NodeLifecycleAction, nodeName?: string) => void;
}


export function DistributedNodes({
  distributed,
  controllerHA,
  showModeHeader = false,
  hostOverview,
  servers,
  onSelectAction,
}: DistributedNodesProps = {}) {
  const { t, i18n } = useTranslation(["servers", "admin"]);
  const { isOwner } = useTier();
  const cfg = useConfig();
  const inRouter = useInRouterContext();

  const mode: NodeClusterMode = resolveNodeMode(distributed);
  const effectiveHA = controllerHA ?? !!cfg?.controllerHA;
  const buildVersion = cfg?.build?.version;

  const nodes = useAsync(
    () => (mode === "distributed" ? api.nodes() : Promise.resolve(null)),
    [mode],
    { coalesce: true },
  );
  const fleetUsage = useAsync(
    () =>
      mode === "unknown" || typeof api.fleetUsage !== "function"
        ? Promise.resolve(null)
        : Promise.resolve()
            .then(() => api.fleetUsage({ freeMemory: true }))
            .catch(() => null),
    [mode],
    { coalesce: true },
  );
  const hasExternalServers = servers !== undefined;
  const fetchedFleet = useAsync(
    () =>
      mode === "unknown" || hasExternalServers || typeof api.fleet !== "function"
        ? Promise.resolve(null)
        : Promise.resolve()
            .then(() => api.fleet())
            .catch(() => null),
    [mode, hasExternalServers],
    { coalesce: true },
  );

  const { reload: reloadNodes } = nodes;
  const { reload: reloadFleetUsage } = fleetUsage;
  const { reload: reloadFetchedFleet } = fetchedFleet;

  const reloadAll = useCallback(() => {
    if (mode === "distributed") reloadNodes();
    if (mode !== "unknown") {
      reloadFleetUsage();
      if (!hasExternalServers) reloadFetchedFleet();
    }
  }, [mode, hasExternalServers, reloadNodes, reloadFleetUsage, reloadFetchedFleet]);

  usePolling(reloadAll, 10_000);
  useRefreshSignal(reloadAll);

  const [filter, setFilter] = useState<NodeFilterValue>("all");
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(1);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});

  const allFleetServers = useMemo(() => servers ?? fetchedFleet.data ?? [], [servers, fetchedFleet.data]);
  const serversByNode = useMemo(() => groupServersByNode(allFleetServers), [allFleetServers]);
  const localSortedServers = useMemo(() => [...allFleetServers].sort(compareNodeServers), [allFleetServers]);

  const usageByNode = useMemo(() => {
    const map = new Map<string, NodeUsage>();
    for (const u of fleetUsage.data?.nodes ?? []) map.set(u.name, u);
    return map;
  }, [fleetUsage.data]);

  const freeMemByNode = useMemo(() => {
    const map = new Map<string, NodeFreeMemory>();
    for (const m of fleetUsage.data?.freeMemory ?? []) map.set(m.node, m);
    return map;
  }, [fleetUsage.data]);

  const localControllerName = hostOverview?.host || fleetUsage.data?.nodes?.[0]?.name || "localhost";
  const effectiveNodes = useMemo<ExecutionNode[]>(() => {
    if (mode === "single") {
      return [
        {
          name: localControllerName,
          role: "controller",
          ready: true,
          approved: true,
          addresses: [],
          architecture: "",
          k3sVersion: "",
          felisVersion: hostOverview?.version || buildVersion,
          fenced: false,
        },
      ];
    }
    return nodes.data ?? [];
  }, [mode, localControllerName, hostOverview?.version, buildVersion, nodes.data]);

  const controller = effectiveNodes.find((n) => n.role === "controller");
  const controllers = effectiveNodes.filter((n) => n.role === "controller").map((n) => n.name);
  // A lost worker's worlds can be failed over; with controller high availability, a lost
  // controller's too, the control plane carrying on on another one.
  const failsOver = (n: ExecutionNode) =>
    !n.ready && (n.role === "worker" || (n.role === "controller" && effectiveHA));

  const sortedNodes = useMemo(
    () =>
      [...effectiveNodes].sort((a, b) => compareNodesByHealth(a, b, controller, buildVersion)),
    [effectiveNodes, controller, buildVersion],
  );

  const counts = useMemo(() => {
    const res = { online: 0, attention: 0, offline: 0, fenced: 0 };
    for (const n of sortedNodes) {
      res[nodeHealthCategory(n, isNodeBehind(n, controller, buildVersion))] += 1;
    }
    return res;
  }, [sortedNodes, controller, buildVersion]);

  const effectiveFilter = filter !== "all" && counts[filter] === 0 ? "all" : filter;

  const { clusterFreeBytes, clusterCapBytes } = useMemo(() => {
    let free = 0;
    let cap = 0;
    for (const n of sortedNodes) {
      if (!n.ready) continue;
      const m = freeMemByNode.get(n.name);
      if (m?.capacity && m.capacity > 0) {
        cap += m.capacity;
        free += Math.max(0, m.bytes);
      }
    }
    return { clusterFreeBytes: free, clusterCapBytes: cap };
  }, [sortedNodes, freeMemByNode]);

  const serversForNode = useCallback(
    (nodeName: string) => (mode === "single" ? localSortedServers : serversByNode.get(nodeName) ?? []),
    [mode, localSortedServers, serversByNode],
  );

  const q = search.trim().toLowerCase();
  const filteredNodes = useMemo(
    () =>
      sortedNodes.filter((n) => {
        if (mode === "distributed" && effectiveFilter !== "all") {
          if (nodeHealthCategory(n, isNodeBehind(n, controller, buildVersion)) !== effectiveFilter) return false;
        }
        if (mode === "distributed" && sortedNodes.length > NODE_SEARCH_THRESHOLD && q) {
          const hitNode =
            n.name.toLowerCase().includes(q) || (n.addresses ?? []).some((a) => a.toLowerCase().includes(q));
          if (hitNode) return true;
          return serversForNode(n.name).some(
            (s) => s.name.toLowerCase().includes(q) || (s.displayName?.toLowerCase().includes(q) ?? false),
          );
        }
        return true;
      }),
    [sortedNodes, mode, effectiveFilter, controller, buildVersion, q, serversForNode],
  );

  const totalPages = Math.max(1, Math.ceil(filteredNodes.length / NODE_PAGE_SIZE));
  const safePage = Math.min(page, totalPages);
  const pagedNodes =
    mode === "distributed" && filteredNodes.length > NODE_PAGE_SIZE
      ? filteredNodes.slice((safePage - 1) * NODE_PAGE_SIZE, safePage * NODE_PAGE_SIZE)
      : filteredNodes;

  const toggleExpand = (nodeName: string) =>
    setExpanded((prev) => ({ ...prev, [nodeName]: !prev[nodeName] }));

  const showTable = mode === "single" || (!nodes.error && sortedNodes.length > 0);
  const showDistributedSummary = mode === "distributed" && !nodes.error && sortedNodes.length > 0;
  const showPager = mode === "distributed" && filteredNodes.length > NODE_PAGE_SIZE;

  const modeMeta = NODE_MODE_BADGE[mode];
  const modeBadge = { variant: modeMeta.variant, text: t(modeMeta.key) };

  return (
    <Card className="overflow-hidden">
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3 border-b border-border/75 px-4 py-3">
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle className="text-sm font-semibold">
            {showModeHeader ? t("nodes_cluster_title") : t("nodes")}
          </CardTitle>
          {showModeHeader && <Badge variant={modeBadge.variant}>{modeBadge.text}</Badge>}
          {showModeHeader && mode === "distributed" && (
            <Badge variant={effectiveHA ? "default" : "muted"}>
              {t(effectiveHA ? "admin:platform_distribution_ha_enabled" : "admin:platform_distribution_ha_disabled")}
            </Badge>
          )}
        </div>
        {showModeHeader && (
          <div className="flex flex-wrap items-center gap-2">
            {isOwner && onSelectAction && mode === "distributed" && (
              <Button type="button" size="sm" onClick={() => onSelectAction("join")}>
                <Plus className="mr-1 h-3.5 w-3.5" />
                {t("nodes_add_worker")}
              </Button>
            )}
            {isOwner && onSelectAction && mode === "single" && (
              <Button type="button" size="sm" onClick={() => onSelectAction("enable")}>
                {t("nodes_enable_distributed")}
              </Button>
            )}
            <Button asChild={inRouter} variant="outline" size="sm">
              {inRouter ? (
                <Link to="/servers">{t("admin:platform_distribution_servers")}</Link>
              ) : (
                <span>{t("admin:platform_distribution_servers")}</span>
              )}
            </Button>
          </div>
        )}
      </CardHeader>

      <CardContent className="p-0">
        {mode === "unknown" && (
          <p className="px-4 py-3 text-sm leading-relaxed text-muted-foreground">
            {t("admin:platform_distribution_architecture")}
          </p>
        )}

        {mode === "distributed" && nodes.loading && sortedNodes.length === 0 && (
          <p role="status" className="flex items-center gap-2 p-4 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("nodes_loading")}
          </p>
        )}

        {mode === "distributed" && !nodes.loading && !nodes.error && nodes.data?.length === 0 && (
          <p className="p-4 text-sm text-muted-foreground">{t("nodes_empty")}</p>
        )}

        {mode === "distributed" && !!nodes.error && (
          <div className="p-4">
            <InlineError message={humanizeError(nodes.error)} />
          </div>
        )}

        {showDistributedSummary && (
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/65 px-4 py-2 text-xs text-muted-foreground">
            <div className="flex flex-wrap items-center gap-1">
              <button
                type="button"
                aria-pressed={effectiveFilter === "all"}
                onClick={() => {
                  setFilter("all");
                  setPage(1);
                }}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 transition-colors",
                  effectiveFilter === "all"
                    ? "border-border bg-accent font-medium text-foreground"
                    : "border-transparent hover:bg-accent hover:text-foreground",
                )}
              >
                <span className="tabular-nums">{t("nodes_count", { count: sortedNodes.length })}</span>
              </button>
              <span className="px-0.5 opacity-40">·</span>
              {(
                [
                  { value: "online", label: t("nodes_status_online"), count: counts.online, dot: "bg-primary", always: true },
                  { value: "attention", label: t("nodes_status_attention"), count: counts.attention, dot: "bg-amber-500", always: false },
                  { value: "offline", label: t("nodes_status_offline"), count: counts.offline, dot: "bg-destructive", always: false },
                  { value: "fenced", label: t("nodes_status_fenced"), count: counts.fenced, dot: "bg-muted-foreground/70", always: false },
                ] as const
              )
                .filter((item) => item.always || item.count > 0)
                .map((item) => (
                  <button
                    key={item.value}
                    type="button"
                    aria-pressed={effectiveFilter === item.value}
                    onClick={() => {
                      setFilter(item.value);
                      setPage(1);
                    }}
                    className={cn(
                      "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 transition-colors",
                      effectiveFilter === item.value
                        ? "border-border bg-accent font-medium text-foreground"
                        : "border-transparent hover:bg-accent hover:text-foreground",
                    )}
                  >
                    <span className={cn("h-1.5 w-1.5 rounded-full", item.dot)} />
                    <span>{item.label}</span>
                    <span className="font-mono tabular-nums text-foreground">{item.count}</span>
                  </button>
                ))}
              {clusterCapBytes > 0 && (
                <>
                  <span className="px-0.5 opacity-40">·</span>
                  <span>
                    {t("nodes_free_memory")}{" "}
                    <span className="font-mono tabular-nums text-foreground">{formatBytes(clusterFreeBytes)}</span>
                    {" / "}
                    <span className="font-mono tabular-nums">{formatBytes(clusterCapBytes)}</span>
                  </span>
                </>
              )}
            </div>

            {sortedNodes.length > NODE_SEARCH_THRESHOLD && (
              <div className="relative w-52">
                <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-muted-foreground" />
                <Input
                  value={search}
                  onChange={(e) => {
                    setSearch(e.target.value);
                    setPage(1);
                  }}
                  placeholder={t("nodes_search_placeholder")}
                  aria-label={t("nodes_search_placeholder")}
                  className="h-7 pl-7 text-xs"
                />
              </div>
            )}
          </div>
        )}

        {showTable && (
          <>
            <div
              className={cn(
                NODE_ROW_GRID,
                "hidden border-b border-border/75 bg-muted/40 px-4 py-2 text-[11px] font-medium text-muted-foreground",
              )}
            >
              <span>{t("nodes_col_node")}</span>
              <span>{t("nodes_col_status")}</span>
              <span>{t("nodes_col_load")}</span>
              <span>{t("nodes_col_servers")}</span>
              <span className="text-right">{t("nodes_col_actions")}</span>
            </div>

            {pagedNodes.length === 0 ? (
              <p className="px-4 py-6 text-center text-xs text-muted-foreground">{t("nodes_empty_filtered")}</p>
            ) : (
              <ul className="divide-y divide-border/60 text-sm">
                {pagedNodes.map((n) => {
                  const nodeBehind = isNodeBehind(n, controller, buildVersion);
                  const category = nodeHealthCategory(n, nodeBehind);
                  const isExpanded = !!expanded[n.name];
                  const nodeServers = serversForNode(n.name);
                  const runningCount = nodeServers.filter((s) => shownPhase(s) === "Running").length;
                  const addresses = (n.addresses ?? []).join(", ");
                  const versionLabel = formatNodeVersion(n.k3sVersion, n.felisVersion);
                  const metaLine = [addresses, n.architecture, versionLabel].filter(Boolean).join(" · ");
                  const showApproveAction =
                    isOwner && !!onSelectAction && mode === "distributed" && n.ready && n.role === "worker" && !n.approved && !n.fenced;
                  const showUpgradeAction =
                    !showApproveAction && isOwner && !!onSelectAction && mode === "distributed" && n.ready && nodeBehind;
                  const showFailover = isOwner && mode === "distributed" && failsOver(n);
                  const showUnfence = isOwner && mode === "distributed" && n.role === "controller" && n.fenced && n.ready;
                  const hasAction = showFailover || showUnfence || showApproveAction || showUpgradeAction;

                  return (
                    <li key={n.name} className={cn("transition-colors", isExpanded && "bg-accent/15")}>
                      <div
                        onClick={(e) => {
                          if ((e.target as HTMLElement).closest("button, a, input")) return;
                          toggleExpand(n.name);
                        }}
                        className={cn(
                          NODE_ROW_GRID,
                          "flex cursor-pointer flex-col gap-2 px-4 py-2.5 transition-colors hover:bg-accent/35",
                        )}
                      >
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <button
                              type="button"
                              aria-expanded={isExpanded}
                              aria-label={t(isExpanded ? "nodes_toggle_collapse" : "nodes_toggle_expand", { node: n.name })}
                              onClick={() => toggleExpand(n.name)}
                              className="rounded p-0.5 text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                            >
                              <ChevronRight className={cn("h-3.5 w-3.5 transition-transform", isExpanded && "rotate-90")} />
                            </button>
                            <span className={cn("h-1.5 w-1.5 shrink-0 rounded-full", HEALTH_DOT_CLASS[category])} />
                            <code className="truncate font-mono text-[13px] font-semibold text-foreground">{n.name}</code>
                            <Badge variant="muted">
                              {t(NODE_ROLE_KEY[n.role as keyof typeof NODE_ROLE_KEY] ?? "node_unassigned")}
                            </Badge>
                          </div>
                          {metaLine && (
                            <div className="mt-0.5 truncate pl-7 font-mono text-[11px] text-muted-foreground">{metaLine}</div>
                          )}
                        </div>

                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge variant={n.ready ? "default" : "destructive"}>
                            {n.ready ? t("node_online") : t("node_offline")}
                          </Badge>
                          {n.role === "worker" && (
                            <Badge variant={n.approved ? "default" : "warning"}>
                              {n.approved ? t("node_approved") : t("node_pending")}
                            </Badge>
                          )}
                          {nodeBehind && (
                            <Badge variant="warning" title={t("node_behind_hint")}>
                              {t("node_behind")}
                            </Badge>
                          )}
                          {n.fenced && (
                            <Badge variant="muted" title={t("node_fenced_hint")}>
                              {t("node_fenced")}
                            </Badge>
                          )}
                          {!n.ready && n.lostSince && (
                            <span className="text-xs text-destructive">
                              {t("node_lost_since", { when: formatRelative(n.lostSince, Date.now(), i18n.language) })}
                            </span>
                          )}
                        </div>

                        <div>
                          <NodeLoadCell
                            ready={n.ready}
                            category={category}
                            usage={usageByNode.get(n.name)}
                            freeMem={freeMemByNode.get(n.name)}
                            hostMemory={mode === "single" ? hostOverview?.memory : undefined}
                          />
                        </div>

                        <div className="text-xs">
                          {nodeServers.length === 0 ? (
                            <span className="text-muted-foreground">{t("nodes_servers_zero")}</span>
                          ) : (
                            <span className="font-mono tabular-nums text-foreground">
                              {runningCount}{" "}
                              <span className="font-sans text-muted-foreground">
                                {t("nodes_servers_ratio", { total: nodeServers.length })}
                              </span>
                            </span>
                          )}
                        </div>

                        <div className="flex items-center justify-end gap-1.5">
                          {showFailover && <FailoverDialog node={n.name} controllers={controllers} onChanged={nodes.reload} />}
                          {showUnfence && <UnfenceController node={n.name} onChanged={nodes.reload} />}
                          {showApproveAction && (
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              className="h-7 border-amber-500/40 bg-amber-500/10 text-xs text-amber-700 hover:bg-amber-500/20 dark:text-amber-300"
                              onClick={() => onSelectAction!("approve", n.name)}
                            >
                              {t("nodes_action_approve")}
                            </Button>
                          )}
                          {showUpgradeAction && (
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              className="h-7 border-amber-500/40 bg-amber-500/10 text-xs text-amber-700 hover:bg-amber-500/20 dark:text-amber-300"
                              onClick={() => onSelectAction!("upgrade", n.name)}
                            >
                              {t("nodes_action_upgrade")}
                            </Button>
                          )}
                          {!hasAction && <span className="text-muted-foreground">—</span>}
                        </div>
                      </div>

                      {isExpanded && (
                        <div className="border-t border-border/50 bg-muted/35 px-4 py-3 pl-11">
                          <NodeServerPanel felisVersion={n.felisVersion} servers={nodeServers} />
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            )}

            {mode === "single" && (
              <div className="border-t border-border/65 bg-muted/35 px-4 py-2.5 text-xs text-muted-foreground">
                {t("nodes_single_footer")}
              </div>
            )}

            {showPager && (
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/65 bg-muted/35 px-4 py-2 text-xs text-muted-foreground">
                <span>
                  {t("nodes_page_summary", {
                    from: (safePage - 1) * NODE_PAGE_SIZE + 1,
                    to: Math.min(safePage * NODE_PAGE_SIZE, filteredNodes.length),
                    total: filteredNodes.length,
                  })}
                </span>
                <div>
                  <Pagination page={safePage} pageSize={NODE_PAGE_SIZE} total={filteredNodes.length} onChange={setPage} />
                </div>
              </div>
            )}
          </>
        )}
      </CardContent>
    </Card>
  );
}

// A fenced controller that is online again returns to service from its row. A fenced worker
// returns through approval under Node operations instead, which checks it again.
