import type { TFunction } from "i18next";
import type { Build, BuildStatus } from "@/lib/types";

export const PAGE_SIZE = 10;
export const POLL_MS = 4000;
export const SEARCH_DEBOUNCE_MS = 300;
// The server caps a submission page at submit.MaxListLimit (100).
export const SUBMISSION_PICK_LIMIT = 100;

export const isActive = (b: Build): boolean => b.status === "pending" || b.status === "building";

export const BUILD_STATUSES: BuildStatus[] = ["pending", "building", "succeeded", "failed", "cancelled"];

// Match localized build status labels back to backend enum codes before querying.
export function serverQuery(search: string, t: TFunction): string {
  const q = search.trim();
  const status = BUILD_STATUSES.find((s) => t(`admin:build_status_${s}`).toLowerCase() === q.toLowerCase());
  return status ?? q;
}

export const STATUS_BADGE_STYLE: Record<BuildStatus, string> = {
  pending: "bg-amber-500/10 text-amber-500 border-amber-500/20 animate-status-breathe",
  building: "bg-blue-500/10 text-blue-500 border-blue-500/20 animate-status-breathe",
  succeeded: "bg-emerald-500/10 text-emerald-500 border-emerald-500/20",
  failed: "bg-rose-500/10 text-rose-500 border-rose-500/20",
  cancelled: "bg-zinc-500/10 text-zinc-400 border-zinc-500/20",
};

export function formatDuration(
  createdAt: string,
  finishedAt: string | undefined,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const start = new Date(createdAt).getTime();
  if (!Number.isFinite(start)) return "";
  const end = finishedAt ? new Date(finishedAt).getTime() : Date.now();
  if (!Number.isFinite(end) || end < start) return "";
  const diffSec = Math.round((end - start) / 1000);
  if (diffSec < 60) {
    return t("build_duration_seconds", { s: diffSec });
  }
  return t("build_duration_minutes", { m: Math.floor(diffSec / 60), s: diffSec % 60 });
}
