import type { TFunction } from "i18next";
import { formatBytes } from "./format";
import type { PlatformUsagePoint, ServerDiskUsage, ServerStatus } from "./types";

export function measuredDisk(disk?: ServerDiskUsage): ServerDiskUsage | undefined {
  return disk?.coverage === "none" ? undefined : disk;
}

/** limitsInForce prefers the limits of the running process, which keeps the old ones until a restart. */
export function limitsInForce(data: Pick<ServerStatus, "cpu" | "memory" | "runningCpu" | "runningMemory">) {
  return {
    cpu: data.runningCpu ?? data.cpu,
    memory: data.runningMemory ?? data.memory,
    pending: data.runningCpu !== undefined || data.runningMemory !== undefined,
  };
}

export function cpuLimitMilli(limit?: string): number | null {
  const milli = limit?.endsWith("m") ? Number(limit.slice(0, -1)) : Number(limit) * 1000;
  return milli > 0 ? milli : null;
}

export function cpuUsage(t: TFunction, milli: number | undefined, limit?: string): string {
  if (milli === undefined) return "—";
  const max = cpuLimitMilli(limit);
  if (max) return `${(milli / max * 100).toFixed(1)}%`;
  return t("common:cpu_cores", { value: (milli / 1000).toFixed(milli < 1000 ? 2 : 1) });
}

export function memoryLimit(limit?: string): number | null {
  const numeric = Number(limit);
  if (Number.isFinite(numeric) && numeric > 0) return numeric;
  const m = /^(\d+(?:\.\d+)?)([KMGTPE]i?|k)?$/.exec(limit ?? "");
  if (!m) return null;
  const unit = m[2] ?? "";
  const power = "KMGTPE".indexOf(unit[0]?.toUpperCase() ?? "") + 1;
  const base = unit.endsWith("i") ? 1024 : 1000;
  return Number(m[1]) * (unit ? base ** power : 1);
}

export function memoryUsage(bytes: number | undefined, limit?: string): string {
  if (bytes === undefined) return "—";
  const max = memoryLimit(limit);
  return max ? `${formatBytes(bytes)} / ${formatBytes(max)}` : formatBytes(bytes);
}

export type UsageTone = "default" | "warn" | "danger";

export function ioLatencyTone(latencyMs?: number, pressurePct?: number): UsageTone {
  if ((pressurePct != null && pressurePct >= 30) || (latencyMs != null && latencyMs >= 25)) return "danger";
  if ((pressurePct != null && pressurePct >= 10) || (latencyMs != null && latencyMs >= 10)) return "warn";
  return "default";
}

export function formatLatencyMs(ms: number): string {
  return `${ms < 100 ? ms.toFixed(1) : Math.round(ms)} ms`;
}

export function formatPressurePct(pct: number): string {
  return pct > 0 && pct < 1 ? `${pct.toFixed(1)}%` : `${Math.round(pct)}%`;
}

export function extractIoLatencySeries(
  history: readonly PlatformUsagePoint[],
): { at: string; value: number }[] {
  return history.flatMap((p) => (p.ioLatencyMs == null ? [] : [{ at: p.at, value: p.ioLatencyMs }]));
}
