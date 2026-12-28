import { shownPhase } from "@/components/phase.utils";
import type { ExecutionNode, FleetServer, NodeLifecycleAction, Phase } from "@/lib/types";

export const NODE_ACTIONS: readonly NodeLifecycleAction[] = [
  "enable", "join", "approve", "upgrade", "fence", "unfence", "enable-ha", "join-controller",
];

export const NODE_SEARCH_THRESHOLD = 8;
export const NODE_PAGE_SIZE = 10;
export const NODE_MANY_SERVERS_THRESHOLD = 8;
export const NODE_SERVERS_INITIAL_LIMIT = 12;

export type NodeHealthCategory = "offline" | "attention" | "fenced" | "online";
export type NodeServerCategory = "running" | "failed" | "stopped";

/** isPendingWorker covers a worker that has just joined, whose role stays empty until it is approved. */
export function isPendingWorker(node: ExecutionNode): boolean {
  return node.role !== "controller" && !node.approved && !node.removed;
}

export function isNodeBehind(node: ExecutionNode, controller?: ExecutionNode): boolean {
  return node.role !== "controller" && !!node.k3sVersion && !!controller?.k3sVersion && node.k3sVersion !== controller.k3sVersion;
}

export function nodeHealthCategory(node: ExecutionNode, behind: boolean): NodeHealthCategory {
  if (!node.ready) return "offline";
  if (node.fenced) return "fenced";
  if (isPendingWorker(node) || behind) return "attention";
  return "online";
}

function nodeSortRank(node: ExecutionNode, controller?: ExecutionNode): number {
  const cat = nodeHealthCategory(node, isNodeBehind(node, controller));
  if (cat === "offline") return 0;
  if (cat === "attention") return 1;
  if (cat === "fenced") return 2;
  return node.role === "controller" ? 3 : 4;
}

export function compareNodesByHealth(a: ExecutionNode, b: ExecutionNode, controller?: ExecutionNode): number {
  return nodeSortRank(a, controller) - nodeSortRank(b, controller) || a.name.localeCompare(b.name);
}

const SERVER_SORT_RANK: Record<Phase, number> = {
  Failed: 0,
  Starting: 1,
  Running: 2,
  Stopping: 3,
  Hibernating: 4,
  Hibernated: 5,
  Stopped: 6,
  Unknown: 7,
};

export function serverRowCategory(server: Pick<FleetServer, "phase" | "desiredState">): NodeServerCategory {
  const phase = shownPhase(server);
  if (phase === "Failed") return "failed";
  if (phase === "Running" || phase === "Starting") return "running";
  return "stopped";
}

export function compareNodeServers(
  a: Pick<FleetServer, "name" | "phase" | "desiredState">,
  b: Pick<FleetServer, "name" | "phase" | "desiredState">,
): number {
  const rankA = SERVER_SORT_RANK[shownPhase(a)] ?? 7;
  const rankB = SERVER_SORT_RANK[shownPhase(b)] ?? 7;
  return rankA - rankB || a.name.localeCompare(b.name);
}

export function groupServersByNode(servers: readonly FleetServer[]): Map<string, FleetServer[]> {
  const map = new Map<string, FleetServer[]>();
  for (const srv of servers) {
    if (!srv.nodeName) continue;
    const list = map.get(srv.nodeName);
    if (list) list.push(srv);
    else map.set(srv.nodeName, [srv]);
  }
  for (const list of map.values()) {
    list.sort(compareNodeServers);
  }
  return map;
}
