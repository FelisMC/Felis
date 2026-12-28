import type { TFunction } from "i18next";
import { formatCores, formatLeftGiB } from "@/components/create-server/createServer.utils";
import { ServerPhase } from "@/lib/domain";
import { cpuLimitMilli, memoryLimit } from "@/lib/resourceUsage";
import type { NodeFreeMemory, ServerQuota, ServerStatus } from "@/lib/types";

/** Memory and storage in MiB, CPU in millicores; an absent entry has no limit or is unknown. */
export interface ResourceAmounts {
  memory?: number;
  storage?: number;
  cpu?: number;
}

export interface ResourceRoom {
  /** What sets max: the free memory of the host, or the owner's quota. */
  by: "host" | "quota";
  max: ResourceAmounts;
  current: Required<ResourceAmounts>;
}

const PLACED_STAGES = new Set(["preparing", "installing", "booting"]);

const OVER_TONES: Record<ResourceRoom["by"], string> = {
  host: "text-amber-700 dark:text-amber-300",
  quota: "text-destructive",
};

const mebibytes = (quantity?: string) => (memoryLimit(quantity) ?? 0) / 2 ** 20;

export function currentAmounts(data: Pick<ServerStatus, "memory" | "storageSize" | "cpu">): Required<ResourceAmounts> {
  return { memory: mebibytes(data.memory), storage: mebibytes(data.storageSize), cpu: cpuLimitMilli(data.cpu) ?? 0 };
}

/** heldMemory is the memory the host already sets aside for this server, which a restart frees again. */
export function heldMemory(data: Pick<ServerStatus, "phase" | "memory" | "runningMemory" | "startup">): number {
  if (data.phase === ServerPhase.Running) return mebibytes(data.runningMemory ?? data.memory);
  const starting = data.phase === ServerPhase.Starting && PLACED_STAGES.has(data.startup?.stage ?? "");
  const crashing = data.phase === ServerPhase.Failed && data.startup?.logsAvailable === true;
  return starting || crashing ? mebibytes(data.memory) : 0;
}

/** hostRoom takes the server's own node, or the roomiest one while it has none. */
export function hostRoom(free: NodeFreeMemory[], nodeName: string | undefined, held: number): ResourceAmounts {
  const nodes = nodeName ? free.filter((n) => n.node === nodeName) : free;
  if (nodes.length === 0) return {};
  return { memory: Math.max(...nodes.map((n) => n.bytes)) / 2 ** 20 + held };
}

/** quotaRoom never goes below the current amounts, which an owner over the quota may keep. */
export function quotaRoom({ limits, usage }: ServerQuota, current: Required<ResourceAmounts>): ResourceAmounts {
  const room = (limit: number | null | undefined, used: number, own: number) =>
    limit == null ? undefined : Math.max(own, limit - used + own);
  return {
    memory: room(limits?.max_memory_mb, usage.memory_mb, current.memory),
    storage: room(limits?.max_storage_gb == null ? null : limits.max_storage_gb * 1024, usage.storage_mb, current.storage),
    cpu: room(limits?.max_cpu_milli, usage.cpu_milli, current.cpu),
  };
}

/** roomLine says how far a resource can be raised, and marks a raise past it. */
export function roomLine(
  room: ResourceRoom | null,
  resource: keyof ResourceAmounts,
  value: number | null,
  t: TFunction,
): { text: string; tone?: string } | null {
  const max = room?.max[resource];
  if (!room || max === undefined) return null;
  const over = value !== null && value > max && value > room.current[resource];
  const amount = resource === "cpu" ? t("common:cpu_cores", { value: formatCores(max) }) : `${formatLeftGiB(max)} GiB`;
  return { text: t(`settings_${room.by}_${over ? "over" : "max"}`, { max: amount }), tone: over ? OVER_TONES[room.by] : undefined };
}
