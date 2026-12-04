import { ChevronRight } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { FailoverDialog } from "@/components/FailoverDialog";
import { shownPhase } from "@/components/PhaseBadge";
import { formatRelative } from "@/lib/format";
import { isNodeBehind, nodeHealthCategory } from "@/lib/nodes";
import type {
  ExecutionNode,
  FleetServer,
  HostOverview,
  NodeFreeMemory,
  NodeLifecycleAction,
  NodeUsage,
} from "@/lib/types";
import { cn } from "@/lib/utils";
import { UnfenceController } from "./NodeDialogs";
import { NodeLoadCell, NodeServerPanel } from "./NodePanels";
import {
  formatNodeVersion,
  HEALTH_DOT_CLASS,
  NODE_ROLE_KEY,
  NODE_ROW_GRID,
  nodeCanFailOver,
  type NodeClusterMode,
} from "./distributedNodes.utils";

interface NodeListRowProps {
  node: ExecutionNode;
  mode: NodeClusterMode;
  effectiveHA: boolean;
  controller?: ExecutionNode;
  controllers: string[];
  buildVersion?: string;
  isOwner: boolean;
  isExpanded: boolean;
  nodeServers: FleetServer[];
  usage?: NodeUsage;
  freeMem?: NodeFreeMemory;
  hostMemory?: HostOverview["memory"];
  onToggleExpand: (nodeName: string) => void;
  onReloadNodes: () => void;
  onSelectAction?: (action: NodeLifecycleAction, nodeName?: string) => void;
}

export function NodeListRow({
  node: n,
  mode,
  effectiveHA,
  controller,
  controllers,
  buildVersion,
  isOwner,
  isExpanded,
  nodeServers,
  usage,
  freeMem,
  hostMemory,
  onToggleExpand,
  onReloadNodes,
  onSelectAction,
}: NodeListRowProps) {
  const { t, i18n } = useTranslation(["servers"]);
  const nodeBehind = isNodeBehind(n, controller, buildVersion);
  const category = nodeHealthCategory(n, nodeBehind);
  const runningCount = nodeServers.filter((s) => shownPhase(s) === "Running").length;
  const addresses = (n.addresses ?? []).join(", ");
  const versionLabel = formatNodeVersion(n.k3sVersion, n.felisVersion);
  const metaLine = [addresses, n.architecture, versionLabel].filter(Boolean).join(" · ");

  const showApproveAction =
    isOwner && !!onSelectAction && mode === "distributed" && n.ready && n.role === "worker" && !n.approved && !n.fenced;
  const showUpgradeAction =
    !showApproveAction && isOwner && !!onSelectAction && mode === "distributed" && n.ready && nodeBehind;
  const showFailover = isOwner && mode === "distributed" && nodeCanFailOver(n, effectiveHA);
  const showUnfence = isOwner && mode === "distributed" && n.role === "controller" && n.fenced && n.ready;
  const hasAction = showFailover || showUnfence || showApproveAction || showUpgradeAction;
  const toggleLabel = t(isExpanded ? "nodes_toggle_collapse" : "nodes_toggle_expand", { node: n.name });

  return (
    <li className={cn("transition-colors", isExpanded && "bg-accent/15")}>
      <div
        onClick={(e) => {
          if ((e.target as HTMLElement).closest("button, a, input")) return;
          onToggleExpand(n.name);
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
              aria-label={toggleLabel}
              onClick={() => onToggleExpand(n.name)}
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
            usage={usage}
            freeMem={freeMem}
            hostMemory={hostMemory}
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
          {showFailover && <FailoverDialog node={n.name} controllers={controllers} onChanged={onReloadNodes} />}
          {showUnfence && <UnfenceController node={n.name} onChanged={onReloadNodes} />}
          {showApproveAction && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className={cn(
                "h-7 border-amber-500/40 bg-amber-500/10 text-xs text-amber-700",
                "hover:bg-amber-500/20 dark:text-amber-300",
              )}
              onClick={() => onSelectAction?.("approve", n.name)}
            >
              {t("nodes_action_approve")}
            </Button>
          )}
          {showUpgradeAction && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className={cn(
                "h-7 border-amber-500/40 bg-amber-500/10 text-xs text-amber-700",
                "hover:bg-amber-500/20 dark:text-amber-300",
              )}
              onClick={() => onSelectAction?.("upgrade", n.name)}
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
}
