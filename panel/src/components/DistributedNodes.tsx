import { useCallback, useMemo, useState } from "react";
import { Loader2, Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { FailoverDialog } from "@/components/FailoverDialog";
import { InlineError } from "@/components/MessageLine";
import { Pagination } from "@/components/Pagination";
import { RefreshError } from "@/components/States";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useConfig, usePolling, useRefreshSignal } from "@/lib/hooks";
import {
  NODE_PAGE_SIZE,
  NODE_SEARCH_THRESHOLD,
  compareNodeServers,
  compareNodesByHealth,
  groupServersByNode,
} from "@/lib/nodes";
import { useTier } from "@/lib/tier";
import type {
  ExecutionNode,
  FleetServer,
  HostOverview,
  NodeFreeMemory,
  NodeLifecycleAction,
  NodeUsage,
} from "@/lib/types";
import { cn } from "@/lib/utils";
import { NodeListRow } from "./nodes/NodeListRow";
import { NodesSummaryBar } from "./nodes/NodesSummaryBar";
import {
  buildEffectiveNodes,
  computeClusterFreeMemory,
  countNodeHealth,
  filterDistributedNodes,
  NODE_MODE_BADGE,
  NODE_ROW_GRID,
  referenceController,
  resolveNodeMode,
  type NodeClusterMode,
  type NodeFilterValue,
} from "./nodes/distributedNodes.utils";

export interface DistributedNodesProps {
  /** Deployment mode; null while it is unknown, and undefined counts as distributed. */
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
  const { t } = useTranslation(["servers", "admin"]);
  const { isOwner } = useTier();
  const cfg = useConfig();

  const mode: NodeClusterMode = resolveNodeMode(distributed);
  const effectiveHA = controllerHA ?? !!cfg?.controllerHA;
  const buildVersion = cfg?.build?.version;

  const nodes = useAsync(
    () => (mode === "distributed" ? api.nodes() : Promise.resolve(null)),
    [mode],
    { coalesce: true },
  );
  const fleetUsage = useAsync(
    () => (mode === "unknown" ? Promise.resolve(null) : api.fleetUsage({ freeMemory: true })),
    [mode],
    { coalesce: true },
  );
  const hasExternalServers = servers !== undefined;
  const fetchedFleet = useAsync(
    () => (mode === "unknown" || hasExternalServers ? Promise.resolve(null) : api.fleet()),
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
  const [failover, setFailover] = useState({ node: "", open: false });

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

  const cluster = hostOverview?.host === "kubernetes";
  const usage = fleetUsage.data;
  const localControllerName =
    (!cluster && hostOverview?.host) || usage?.nodes?.[0]?.name || usage?.freeMemory?.[0]?.node || "localhost";
  const effectiveNodes = useMemo<ExecutionNode[]>(
    () => buildEffectiveNodes(mode, localControllerName, hostOverview?.version, buildVersion, nodes.data),
    [mode, localControllerName, hostOverview?.version, buildVersion, nodes.data],
  );

  const controller = referenceController(effectiveNodes);
  const controllers = effectiveNodes.filter((n) => n.role === "controller").map((n) => n.name);
  const sortedNodes = useMemo(
    () => [...effectiveNodes].sort((a, b) => compareNodesByHealth(a, b, controller)),
    [effectiveNodes, controller],
  );

  const counts = useMemo(() => countNodeHealth(sortedNodes, controller), [sortedNodes, controller]);
  const effectiveFilter = filter !== "all" && counts[filter] === 0 ? "all" : filter;

  const { clusterFreeBytes, clusterCapBytes } = useMemo(
    () => computeClusterFreeMemory(sortedNodes, freeMemByNode),
    [sortedNodes, freeMemByNode],
  );

  const serversForNode = useCallback(
    (nodeName: string) => (mode === "single" ? localSortedServers : serversByNode.get(nodeName) ?? []),
    [mode, localSortedServers, serversByNode],
  );

  const q = search.trim().toLowerCase();
  const filteredNodes = useMemo(
    () =>
      filterDistributedNodes(sortedNodes, {
        mode,
        filter: effectiveFilter,
        controller,
        query: q,
        serversForNode,
        searchThreshold: NODE_SEARCH_THRESHOLD,
      }),
    [sortedNodes, mode, effectiveFilter, controller, q, serversForNode],
  );

  const totalPages = Math.max(1, Math.ceil(filteredNodes.length / NODE_PAGE_SIZE));
  const safePage = Math.min(page, totalPages);
  const pagedNodes =
    mode === "distributed" && filteredNodes.length > NODE_PAGE_SIZE
      ? filteredNodes.slice((safePage - 1) * NODE_PAGE_SIZE, safePage * NODE_PAGE_SIZE)
      : filteredNodes;

  const toggleExpand = (nodeName: string) =>
    setExpanded((prev) => ({ ...prev, [nodeName]: !prev[nodeName] }));

  const showTable = sortedNodes.length > 0;
  const showDistributedSummary = mode === "distributed" && showTable;
  const showPager = mode === "distributed" && filteredNodes.length > NODE_PAGE_SIZE;
  const listError = showTable ? null : nodes.error;
  const refreshError = listError ? null : (nodes.error ?? fetchedFleet.error ?? fleetUsage.error);
  const modeMeta = NODE_MODE_BADGE[mode];
  const haLabelKey = effectiveHA ? "admin:platform_distribution_ha_enabled" : "admin:platform_distribution_ha_disabled";

  return (
    <Card className="overflow-hidden">
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3 border-b border-border/75 px-4 py-3">
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle className="text-sm font-semibold">
            {showModeHeader ? t("nodes_cluster_title") : t("nodes")}
          </CardTitle>
          {showModeHeader && <Badge variant={modeMeta.variant}>{t(modeMeta.key)}</Badge>}
          {showModeHeader && mode === "distributed" && (
            <Badge variant={effectiveHA ? "default" : "muted"}>{t(haLabelKey)}</Badge>
          )}
        </div>
        {showModeHeader && (
          <div className="flex flex-wrap items-center gap-2">
            {isOwner && onSelectAction && (mode === "distributed" || (mode === "single" && cluster)) && (
              <Button type="button" size="sm" onClick={() => onSelectAction("join")}>
                <Plus className="mr-1 h-3.5 w-3.5" />
                {t("nodes_add_worker")}
              </Button>
            )}
            {isOwner && onSelectAction && mode === "single" && !cluster && (
              <Button type="button" size="sm" onClick={() => onSelectAction("enable")}>
                {t("nodes_enable_distributed")}
              </Button>
            )}
            <Button asChild variant="outline" size="sm">
              <Link to="/servers">{t("admin:platform_distribution_servers")}</Link>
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

        {listError != null && (
          <div className="p-4">
            <InlineError message={humanizeError(listError)} />
          </div>
        )}

        {refreshError != null && <RefreshError error={refreshError} className="m-4" />}

        {showDistributedSummary && (
          <NodesSummaryBar
            totalNodes={sortedNodes.length}
            effectiveFilter={effectiveFilter}
            counts={counts}
            clusterFreeBytes={clusterFreeBytes}
            clusterCapBytes={clusterCapBytes}
            search={search}
            onFilterChange={(next) => {
              setFilter(next);
              setPage(1);
            }}
            onSearchChange={(next) => {
              setSearch(next);
              setPage(1);
            }}
          />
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
                {pagedNodes.map((n) => (
                  <NodeListRow
                    key={n.name}
                    node={n}
                    mode={mode}
                    effectiveHA={effectiveHA}
                    controller={controller}
                    isOwner={isOwner}
                    isExpanded={!!expanded[n.name]}
                    nodeServers={serversForNode(n.name)}
                    usage={usageByNode.get(n.name)}
                    freeMem={freeMemByNode.get(n.name)}
                    hostMemory={mode === "single" ? hostOverview?.memory : undefined}
                    onToggleExpand={toggleExpand}
                    onReloadNodes={nodes.reload}
                    onFailOver={(node) => setFailover({ node, open: true })}
                    onSelectAction={onSelectAction}
                  />
                ))}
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

        <FailoverDialog
          key={failover.node}
          node={failover.node}
          open={failover.open}
          onOpenChange={(open) => setFailover((f) => ({ ...f, open }))}
          controllers={controllers}
          onChanged={nodes.reload}
        />
      </CardContent>
    </Card>
  );
}
