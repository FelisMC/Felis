import { shownPhase } from "@/components/phase.utils";
import type { ExecutionNode, FleetServer, Phase } from "@/lib/types";

export const NODE_SEARCH_THRESHOLD = 8;
export const NODE_PAGE_SIZE = 10;
export const NODE_MANY_SERVERS_THRESHOLD = 8;
export const NODE_SERVERS_INITIAL_LIMIT = 12;

export type NodeHealthCategory = "offline" | "attention" | "fenced" | "online";
export type NodeServerCategory = "running" | "failed" | "stopped";

export function isNodeBehind(
  node: ExecutionNode,
  controller?: ExecutionNode,
  buildVersion?: string,
): boolean {
  if (node.role !== "worker") return false;
  if (controller?.k3sVersion && node.k3sVersion && node.k3sVersion !== controller.k3sVersion) return true;
  return !!node.felisVersion && !!buildVersion && node.felisVersion !== buildVersion;
}

export function nodeHealthCategory(node: ExecutionNode, behind: boolean): NodeHealthCategory {
  if (!node.ready) return "offline";
  if (node.fenced) return "fenced";
  if ((node.role === "worker" && !node.approved) || behind) return "attention";
  return "online";
}

function nodeSortRank(node: ExecutionNode, controller?: ExecutionNode, buildVersion?: string): number {
  const cat = nodeHealthCategory(node, isNodeBehind(node, controller, buildVersion));
  if (cat === "offline") return 0;
  if (cat === "attention") return 1;
  if (cat === "fenced") return 2;
  return node.role === "controller" ? 3 : 4;
}

export function compareNodesByHealth(
  a: ExecutionNode,
  b: ExecutionNode,
  controller?: ExecutionNode,
  buildVersion?: string,
): number {
  return (
    nodeSortRank(a, controller, buildVersion) - nodeSortRank(b, controller, buildVersion) ||
    a.name.localeCompare(b.name)
  );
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
