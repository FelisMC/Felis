import type { BuildStatus } from "@/lib/types";

export const PAGE_SIZE = 10;
export const SEARCH_DEBOUNCE_MS = 300;
export const DEFAULT_CONTEXT_LIMIT = 1024 * 1024 * 1024;

// Mirrors admin build status badge tones with player-facing copy keys.
export const BUILD_STATUS_STYLE: Record<BuildStatus, string> = {
  pending: "bg-amber-500/10 text-amber-500 border-amber-500/20 animate-status-breathe",
  building: "bg-blue-500/10 text-blue-500 border-blue-500/20 animate-status-breathe",
  succeeded: "bg-emerald-500/10 text-emerald-500 border-emerald-500/20",
  failed: "bg-rose-500/10 text-rose-500 border-rose-500/20",
  cancelled: "bg-zinc-500/10 text-zinc-400 border-zinc-500/20",
};

export const BUILD_STATUS_I18N: Record<BuildStatus, string> = {
  pending: "build_status_pending",
  building: "build_status_building",
  succeeded: "build_status_succeeded",
  failed: "build_status_failed",
  cancelled: "build_status_cancelled",
};

export function formatBytes(bytes: number, decimals = 2): string {
  if (bytes === 0) return "0 Bytes";
  const k = 1024;
  const dm = decimals < 0 ? 0 : decimals;
  const sizes = ["Bytes", "KB", "MB", "GB", "TB"];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return `${parseFloat((bytes / Math.pow(k, i)).toFixed(dm))} ${sizes[i]}`;
}
