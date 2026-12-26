import type { TFunction } from "i18next";
import { serverNow } from "@/lib/clock";
import type { Build, BuildStatus, Identity } from "@/lib/types";

export const PAGE_SIZE = 10;
export const POLL_MS = 4000;
// The server caps a submission page at submit.MaxListLimit (100).
export const SUBMISSION_PICK_LIMIT = 100;

export const BUILD_ROW_GRID = "md:grid md:grid-cols-[minmax(0,1fr)_6rem_minmax(0,11rem)_5.5rem_5.5rem_10.5rem] md:gap-4";

export const isActive = (b: Build): boolean => b.status === "pending" || b.status === "building";

/** requestedBy reports whether a build was started by this account; the server records its username or ID. */
export function requestedBy(build: Build, identity: Identity | null): boolean {
  if (!identity || !build.requested_by) return false;
  return [identity.username, identity.user_id].includes(build.requested_by);
}

export const BUILD_STATUSES: BuildStatus[] = ["pending", "building", "succeeded", "failed", "cancelled"];

// Match localized build status labels back to backend enum codes before querying.
export function serverQuery(search: string, t: TFunction): string {
  const q = search.trim();
  const status = BUILD_STATUSES.find((s) => t(`admin:build_status_${s}`).toLowerCase() === q.toLowerCase());
  return status ?? q;
}

export function formatDuration(
  createdAt: string,
  finishedAt: string | undefined,
  t: TFunction,
): string {
  const start = new Date(createdAt).getTime();
  if (!Number.isFinite(start)) return "";
  const end = finishedAt ? new Date(finishedAt).getTime() : serverNow();
  if (!Number.isFinite(end) || end < start) return "";
  const diffSec = Math.round((end - start) / 1000);
  if (diffSec < 60) {
    return t("build_duration_seconds", { s: diffSec });
  }
  return t("build_duration_minutes", { m: Math.floor(diffSec / 60), s: diffSec % 60 });
}
