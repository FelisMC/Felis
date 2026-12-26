import { isNodeBehind, nodeHealthCategory, type NodeHealthCategory } from "@/lib/nodes";
import type { ExecutionNode, FleetServer, NodeFreeMemory } from "@/lib/types";

export type NodeClusterMode = "distributed" | "single" | "unknown";
export type NodeFilterValue = "all" | NodeHealthCategory;

export const NODE_MODE_BADGE: Record<NodeClusterMode, { variant: "muted" | "default"; key: string }> = {
  unknown: { variant: "muted", key: "admin:platform_distribution_unknown" },
  distributed: { variant: "default", key: "admin:platform_distribution_enabled" },
  single: { variant: "muted", key: "admin:platform_distribution_disabled" },
};

export const NODE_ROLE_KEY = {
  controller: "nodes_role_controller",
  worker: "nodes_role_worker",
} as const;

export const NODE_ROW_GRID =
  "md:grid md:grid-cols-[minmax(13rem,2.1fr)_minmax(10rem,1.35fr)_minmax(10.5rem,1.3fr)_minmax(6.5rem,0.85fr)_minmax(7.5rem,auto)] md:items-center md:gap-3";

export const HEALTH_DOT_CLASS: Record<NodeHealthCategory, string> = {
  offline: "bg-destructive",
  attention: "bg-amber-500",
  fenced: "bg-muted-foreground/70",
  online: "bg-primary",
};

export function resolveNodeMode(distributed: boolean | null | undefined): NodeClusterMode {
  if (distributed === null) return "unknown";
  if (distributed === false) return "single";
  return "distributed";
}

export function formatNodeVersion(k3sVersion?: string, felisVersion?: string): string {
  if (k3sVersion) return `k3s ${k3sVersion}`;
  if (felisVersion) return `Felis ${felisVersion}`;
  return "";
}

export function buildEffectiveNodes(
  mode: NodeClusterMode,
  localControllerName: string,
  hostVersion: string | undefined,
  buildVersion: string | undefined,
  nodesData: ExecutionNode[] | null | undefined,
): ExecutionNode[] {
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
        felisVersion: hostVersion || buildVersion,
        fenced: false,
      },
    ];
  }
  return nodesData ?? [];
}

/** The controller the workers' versions are compared with, preferably one that is online. */
export function referenceController(nodes: ExecutionNode[]): ExecutionNode | undefined {
  const controllers = nodes.filter((n) => n.role === "controller");
  return controllers.find((n) => n.ready) ?? controllers[0];
}

export function countNodeHealth(
  sortedNodes: ExecutionNode[],
  controller: ExecutionNode | undefined,
): Record<NodeHealthCategory, number> {
  const res: Record<NodeHealthCategory, number> = { online: 0, attention: 0, offline: 0, fenced: 0 };
  for (const n of sortedNodes) {
    res[nodeHealthCategory(n, isNodeBehind(n, controller))] += 1;
  }
  return res;
}

export function computeClusterFreeMemory(
  sortedNodes: ExecutionNode[],
  freeMemByNode: Map<string, NodeFreeMemory>,
): { clusterFreeBytes: number; clusterCapBytes: number } {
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
}

// Lost workers fail over unconditionally; lost controllers fail over only under controller HA.
export function nodeCanFailOver(node: ExecutionNode, effectiveHA: boolean): boolean {
  return !node.ready && (node.role === "worker" || (node.role === "controller" && effectiveHA));
}

export interface NodeFilterOptions {
  mode: NodeClusterMode;
  filter: NodeFilterValue;
  controller: ExecutionNode | undefined;
  query: string;
  serversForNode: (nodeName: string) => FleetServer[];
  searchThreshold: number;
}

export function filterDistributedNodes(
  nodes: ExecutionNode[],
  { mode, filter, controller, query, serversForNode, searchThreshold }: NodeFilterOptions,
): ExecutionNode[] {
  if (mode !== "distributed") return nodes;
  const searching = query !== "" && nodes.length > searchThreshold;
  return nodes.filter((n) => {
    if (filter !== "all" && nodeHealthCategory(n, isNodeBehind(n, controller)) !== filter) return false;
    if (!searching) return true;
    const hitNode = n.name.toLowerCase().includes(query) || n.addresses.some((a) => a.toLowerCase().includes(query));
    return (
      hitNode ||
      serversForNode(n.name).some(
        (s) => s.name.toLowerCase().includes(query) || (s.displayName?.toLowerCase().includes(query) ?? false),
      )
    );
  });
}
