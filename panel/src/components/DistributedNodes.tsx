import { useCallback, useMemo, useState } from "react";
import { ChevronRight, Loader2, Plus, Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link, useInRouterContext } from "react-router-dom";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { FailoverDialog } from "@/components/FailoverDialog";
import { InlineConfirm } from "@/components/InlineConfirm";
import { InlineError } from "@/components/MessageLine";
import { Pagination } from "@/components/Pagination";
import { PHASE_KEY, shownPhase } from "@/components/PhaseBadge";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { formatBytes, formatRelative } from "@/lib/format";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useConfig, usePolling, useRefreshSignal } from "@/lib/hooks";
import {
  NODE_MANY_SERVERS_THRESHOLD,
  NODE_PAGE_SIZE,
  NODE_SEARCH_THRESHOLD,
  NODE_SERVERS_INITIAL_LIMIT,
  compareNodeServers,
  compareNodesByHealth,
  groupServersByNode,
  isNodeBehind,
  nodeHealthCategory,
  serverRowCategory,
  type NodeHealthCategory,
  type NodeServerCategory,
} from "@/lib/nodes";
import { useTier } from "@/lib/tier";
import type { ExecutionNode, FleetServer, HostOverview, NodeFreeMemory, NodeLifecycleAction, NodeUsage } from "@/lib/types";
import { cn } from "@/lib/utils";

const NODE_ROW_GRID =
  "md:grid md:grid-cols-[minmax(13rem,2.1fr)_minmax(10rem,1.35fr)_minmax(10.5rem,1.3fr)_minmax(6.5rem,0.85fr)_minmax(7.5rem,auto)] md:items-center md:gap-3";

const HEALTH_DOT_CLASS: Record<NodeHealthCategory, string> = {
  offline: "bg-destructive",
  attention: "bg-amber-500",
  fenced: "bg-muted-foreground/70",
  online: "bg-primary",
};

type NodeFilterValue = "all" | NodeHealthCategory;
type NodeServerFilterValue = "all" | NodeServerCategory;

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

function serverDotClass(server: FleetServer): string {
  const phase = shownPhase(server);
  if (phase === "Failed") return "bg-destructive";
  if (phase === "Starting") return "bg-amber-500";
  if (phase === "Running") return "bg-primary";
  return "bg-muted-foreground/60";
}

function serverCellMeta(server: FleetServer, t: (key: string) => string): { text: string; className: string } {
  const phase = shownPhase(server);
  if (phase === "Running") {
    return { text: `${server.playersOnline}/${server.playersMax}`, className: "tabular-nums text-muted-foreground" };
  }
  const label = t(PHASE_KEY[phase] ?? "servers:phase_stopped");
  if (phase === "Failed") return { text: label, className: "text-destructive" };
  if (phase === "Starting") return { text: label, className: "text-amber-600 dark:text-amber-400" };
  return { text: label, className: "text-muted-foreground" };
}

function NodeServerPanel({
  felisVersion,
  servers,
}: {
  felisVersion?: string;
  servers: FleetServer[];
}) {
  const { t } = useTranslation("servers");
  const [filter, setFilter] = useState<NodeServerFilterValue>("all");
  const [query, setQuery] = useState("");
  const [showAll, setShowAll] = useState(false);

  if (servers.length === 0) {
    return (
      <p className="text-xs text-muted-foreground">
        {felisVersion ? t("nodes_node_empty_servers_version", { version: felisVersion }) : t("nodes_node_empty_servers")}
      </p>
    );
  }

  const isMany = servers.length > NODE_MANY_SERVERS_THRESHOLD;
  const runCount = servers.filter((s) => serverRowCategory(s) === "running").length;
  const errCount = servers.filter((s) => serverRowCategory(s) === "failed").length;
  const stopCount = servers.filter((s) => serverRowCategory(s) === "stopped").length;
  const effectiveFilter =
    !isMany ||
    filter === "all" ||
    (filter === "running" && runCount > 0) ||
    (filter === "failed" && errCount > 0) ||
    (filter === "stopped" && stopCount > 0)
      ? filter
      : "all";

  const q = query.trim().toLowerCase();
  const filtered = servers.filter((s) => {
    if (isMany && effectiveFilter !== "all" && serverRowCategory(s) !== effectiveFilter) return false;
    if (isMany && q) {
      return s.name.toLowerCase().includes(q) || (s.displayName?.toLowerCase().includes(q) ?? false);
    }
    return true;
  });

  const limit = isMany && !showAll ? NODE_SERVERS_INITIAL_LIMIT : filtered.length;
  const shown = filtered.slice(0, limit);
  const scrollable = isMany && showAll && filtered.length > NODE_SERVERS_INITIAL_LIMIT;

  return (
    <div className="space-y-2">
      {isMany && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1" role="group" aria-label={t("nodes_srv_filter_label")}>
            {(
              [
                { value: "all", label: t("nodes_srv_filter_all"), count: servers.length, dot: "" },
                { value: "running", label: t("nodes_srv_filter_running"), count: runCount, dot: "bg-primary" },
                { value: "failed", label: t("nodes_srv_filter_failed"), count: errCount, dot: "bg-destructive" },
                { value: "stopped", label: t("nodes_srv_filter_stopped"), count: stopCount, dot: "bg-muted-foreground/60" },
              ] as const
            )
              .filter((pill) => pill.value === "all" || pill.count > 0)
              .map((pill) => (
                <button
                  key={pill.value}
                  type="button"
                  aria-pressed={effectiveFilter === pill.value}
                  onClick={() => setFilter(pill.value)}
                  className={cn(
                    "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] transition-colors",
                    effectiveFilter === pill.value
                      ? "border-border bg-card font-medium text-foreground"
                      : "border-transparent text-muted-foreground hover:bg-accent hover:text-foreground",
                  )}
                >
                  {pill.dot && <span className={cn("h-1.5 w-1.5 rounded-full", pill.dot)} />}
                  <span>{pill.label}</span>
                  <span className="font-mono tabular-nums">{pill.count}</span>
                </button>
              ))}
          </div>
          <div className="relative w-44">
            <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-muted-foreground" />
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("nodes_srv_search_placeholder")}
              aria-label={t("nodes_srv_search_placeholder")}
              className="h-7 bg-card pl-7 text-xs"
            />
          </div>
        </div>
      )}

      {filtered.length === 0 ? (
        <p className="py-2 text-xs text-muted-foreground">{t("nodes_srv_empty_filtered")}</p>
      ) : (
        <div className={cn(scrollable && "max-h-56 overflow-y-auto pr-1")}>
          <div className="grid grid-cols-[repeat(auto-fill,minmax(176px,1fr))] gap-1.5">
            {shown.map((s) => {
              const meta = serverCellMeta(s, (k) => t(k));
              return (
                <div
                  key={s.name}
                  title={s.displayName ? `${s.displayName} (${s.name})` : s.name}
                  className="flex min-w-0 items-center justify-between gap-2 rounded-md border border-border/80 bg-card px-2.5 py-1.5 text-xs"
                >
                  <span className="flex min-w-0 items-center gap-1.5">
                    <span className={cn("h-1.5 w-1.5 shrink-0 rounded-full", serverDotClass(s))} />
                    <span className="truncate font-mono font-medium text-foreground">{s.name}</span>
                  </span>
                  <span className={cn("shrink-0 text-[11px]", meta.className)}>{meta.text}</span>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {isMany && filtered.length > NODE_SERVERS_INITIAL_LIMIT && (
        <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5 text-[11px] text-muted-foreground">
          <span>
            {showAll
              ? `${shown.length} / ${filtered.length}`
              : t("nodes_srv_showing_subset", { shown: shown.length, total: filtered.length })}
          </span>
          <button
            type="button"
            onClick={() => setShowAll((prev) => !prev)}
            className="font-medium text-primary hover:underline"
          >
            {showAll
              ? t("nodes_srv_collapse", { limit: NODE_SERVERS_INITIAL_LIMIT })
              : t("nodes_srv_show_all", { total: filtered.length })}
          </button>
        </div>
      )}
    </div>
  );
}

function NodeLoadCell({
  ready,
  category,
  usage,
  freeMem,
  hostMemory,
}: {
  ready: boolean;
  category: NodeHealthCategory;
  usage?: NodeUsage;
  freeMem?: NodeFreeMemory;
  hostMemory?: HostOverview["memory"];
}) {
  if (!ready) return <span className="text-muted-foreground">—</span>;
  const capBytes =
    freeMem?.capacity && freeMem.capacity > 0
      ? freeMem.capacity
      : hostMemory?.total && hostMemory.total > 0
        ? hostMemory.total
        : undefined;
  const usedBytes =
    usage?.memoryBytes ??
    (capBytes !== undefined && freeMem
      ? Math.max(0, capBytes - freeMem.bytes)
      : capBytes !== undefined && hostMemory
        ? Math.max(0, hostMemory.total - hostMemory.available)
        : undefined);

  if (usage?.cpuMilli == null && (usedBytes == null || capBytes == null)) {
    return <span className="text-muted-foreground">—</span>;
  }

  const pct =
    usedBytes != null && capBytes != null && capBytes > 0
      ? Math.min(100, Math.max(0, Math.round((usedBytes / capBytes) * 100)))
      : null;

  return (
    <div className="space-y-1">
      <div className="font-mono text-xs tabular-nums text-foreground">
        {usage?.cpuMilli != null && <span>CPU {usage.cpuMilli}m</span>}
        {usedBytes != null && capBytes != null && (
          <span className="text-muted-foreground">
            {usage?.cpuMilli != null ? " · " : ""}
            {formatBytes(usedBytes)} / {formatBytes(capBytes)}
          </span>
        )}
      </div>
      {pct !== null && (
        <div className="h-[3px] w-24 overflow-hidden rounded-full bg-border/80">
          <div
            className={cn("h-full rounded-full", category === "online" && pct < 85 ? "bg-primary" : "bg-amber-500")}
            style={{ width: `${pct}%` }}
          />
        </div>
      )}
    </div>
  );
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

  const mode: "distributed" | "single" | "unknown" =
    distributed === null ? "unknown" : distributed === false ? "single" : "distributed";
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

  const modeBadge =
    mode === "unknown"
      ? { variant: "muted" as const, text: t("admin:platform_distribution_unknown") }
      : mode === "distributed"
        ? { variant: "default" as const, text: t("admin:platform_distribution_enabled") }
        : { variant: "muted" as const, text: t("admin:platform_distribution_disabled") };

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
                  const versionLabel = n.k3sVersion
                    ? `k3s ${n.k3sVersion}`
                    : n.felisVersion
                      ? `Felis ${n.felisVersion}`
                      : "";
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
                              {t(n.role === "controller" ? "nodes_role_controller" : n.role === "worker" ? "nodes_role_worker" : "node_unassigned")}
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
function UnfenceController({ node, onChanged }: { node: string; onChanged: () => void }) {
  const { t } = useTranslation("servers");
  const reauth = useReauth();
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [started, setStarted] = useState(false);
  const [error, setError] = useState<string | null>(null);
  async function unfence() {
    setBusy(true); setError(null);
    try {
      await reauth.guard(() => api.startNodeTask({ action: "unfence", name: node, confirmMaintenance: true }));
      setStarted(true); setConfirming(false); onChanged();
    } catch (e) { if (!isReauthCancelled(e)) setError(humanizeError(e)); }
    finally { setBusy(false); }
  }
  return <div className="basis-full space-y-2">
    {started ? <p role="status" className="text-muted-foreground">{t("node_unfence_started")}</p>
      : confirming ? <div className="min-w-[15rem] space-y-2 rounded-md border p-3 text-left"><p className="text-muted-foreground">{t("node_unfence_confirm")}</p><InlineConfirm open confirming={busy} onConfirm={() => void unfence()} onCancel={() => setConfirming(false)} confirmLabel={t("node_unfence")} cancelLabel={t("common:cancel")} confirmVariant="default" className="flex justify-end gap-2" /></div>
      : <Button variant="outline" size="sm" onClick={() => setConfirming(true)}>{t("node_unfence")}</Button>}
    {error && <InlineError message={error} />}
    {reauth.dialog}
  </div>;
}

export function MigrationDialog({ name, nodeName, stopped, onChanged }: {
  name: string; nodeName?: string; stopped: boolean; onChanged: () => void;
}) {
  const { t } = useTranslation("servers");
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [confirmAbort, setConfirmAbort] = useState(false);
  const nodes = useAsync(() => open ? api.nodes() : Promise.resolve(null), [open]);
  const controllerName = nodes.data?.find((n) => n.role === "controller")?.name;
  const progress = useAsync(async () => {
    if (!open) return null;
    try { return await api.migration(name); }
    catch (e) { if ((e as { status?: number }).status === 404) return null; throw e; }
  }, [open, name]);
  usePolling(() => { if (open) progress.reload(); }, 3_000);
  const op = progress.data;
  const failed = op?.state === "failed";
  const active = !!op && !failed && op.state !== "succeeded" && op.state !== "aborted";
  // Worlds move to an approved worker or back to the controller; a server without a node
  // runs on the controller.
  const current = nodeName || controllerName;
  const workers = (nodes.data ?? []).filter((n) => n.ready && !n.fenced && ((n.approved && n.role === "worker") || n.role === "controller") && n.name !== current);
  async function run(retry: boolean) {
    setBusy(true); setError(null);
    try {
      if (retry && op) await api.retryMigration(name, op.id);
      else await api.migrateServer(name, target);
      progress.reload(); onChanged();
    } catch (e) { setError(humanizeError(e)); }
    finally { setBusy(false); }
  }
  // Abandoning keeps the server on its source world; the target node need not be online.
  async function abort() {
    if (!op) return;
    setBusy(true); setError(null);
    try {
      await api.abortMigration(name, op.id);
      setConfirmAbort(false);
      progress.reload(); onChanged();
    } catch (e) { setError(humanizeError(e)); }
    finally { setBusy(false); }
  }
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild><Button size="sm" variant="outline">{t("migration")}</Button></DialogTrigger>
      <DialogContent>
        <DialogHeader><DialogTitle>{t("migration")}</DialogTitle><DialogDescription>{t("migration_hint")}</DialogDescription></DialogHeader>
        {nodeName && <p className="text-sm">{t("node")}: {nodeName}</p>}
        {op && <div className="space-y-1 text-sm" role="status">
          <p>{op.sourceNode} → {op.targetNode}</p>
          <p>{t(op.kind === "failover" ? `failover_state_${op.state}` : `migration_state_${op.state}`, { defaultValue: op.state, target: op.targetNode })}</p>
          <code className="text-xs break-all">{op.id}</code>
          {op.error && <InlineError message={op.error} />}
        </div>}
        {!!progress.error && <InlineError message={humanizeError(progress.error)} />}
        {!!nodes.error && <InlineError message={humanizeError(nodes.error)} />}
        <Label htmlFor={`target-${name}`}>{t("node_choose")}</Label>
        <Select value={target} onValueChange={setTarget} disabled={active || busy || failed}>
          <SelectTrigger id={`target-${name}`}><SelectValue placeholder={t("node_choose")} /></SelectTrigger>
          <SelectContent>{workers.map((n) => <SelectItem key={n.name} value={n.name}>{n.role === "controller" ? t("failover_target_controller", { name: n.name }) : n.name}</SelectItem>)}</SelectContent>
        </Select>
        {!stopped && <p className="text-sm text-muted-foreground">{t("migration_stop")}</p>}
        <InlineError message={error} />
        {failed ? (
          <div className="space-y-3">
            <div className="flex flex-wrap gap-2">
              <Button onClick={() => run(true)} disabled={!stopped || busy || confirmAbort}>{t("common:try_again")}</Button>
              {!confirmAbort && (
                <Button variant="outline" onClick={() => setConfirmAbort(true)} disabled={busy}>{t("migration_abort")}</Button>
              )}
            </div>
            {confirmAbort && (
              <div className="space-y-2 rounded-md border p-3">
                <p className="text-sm text-muted-foreground">{t("migration_abort_confirm")}</p>
                <InlineConfirm
                  open
                  confirming={busy}
                  onConfirm={() => void abort()}
                  onCancel={() => setConfirmAbort(false)}
                  confirmLabel={t("migration_abort")}
                  cancelLabel={t("common:cancel")}
                  className="flex justify-end gap-2"
                />
              </div>
            )}
          </div>
        ) : (
          <Button onClick={() => run(false)} disabled={!stopped || active || busy || progress.loading || !!progress.error || !workers.some((n) => n.name === target)}>{t("migration_start")}</Button>
        )}
      </DialogContent>
    </Dialog>
  );
}
