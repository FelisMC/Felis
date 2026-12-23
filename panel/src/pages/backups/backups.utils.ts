import { ServerPhase } from "@/lib/domain";
import type { Phase, ServerJob } from "@/lib/types";

export const BACKUP_PAGE_SIZE = 20;

interface BackupButtonState {
  backupReady: boolean;
  worldBusy: boolean;
}

export function worldExportTitle(
  t: (key: string) => string,
  { exporting, backupReady, worldBusy }: BackupButtonState & { exporting: { kind: string } | null },
): string | undefined {
  if (exporting?.kind === "backup") return t("export_another");
  if (exporting) return undefined;
  if (!backupReady) return t("backup_requires_settled");
  return t(worldBusy ? "export_world_busy" : "export_world_hint");
}

export function liveBackupTitle(
  t: (key: string) => string,
  { backupReady, worldBusy, phase }: BackupButtonState & { phase: Phase },
): string | undefined {
  if (!backupReady) return t("backup_requires_settled");
  if (worldBusy) return t("backup_world_busy");
  if (phase === ServerPhase.Running) return t("backup_live_hint");
  if (phase === ServerPhase.Hibernated) return t("backup_hibernated_hint");
  return undefined;
}

const BACKUP_REASON_KEY: Record<string, string> = {
  inactive_15d: "reason_inactive",
  released: "reason_released",
  manual: "reason_manual",
  pre_restore: "reason_pre_restore",
  scheduled: "reason_scheduled",
  replica: "reason_replica",
};

export function backupReasonLabel(t: (key: string, opts?: Record<string, unknown>) => string, reason: string): string {
  const key = BACKUP_REASON_KEY[reason];
  return key ? t(key) : t("reason_label", { reason });
}

/** Mirrors the backend delete gate: a running restore Job, or a safety snapshot whose restore has not started, may be reading the archive. */
export function restoreMayRead(jobs: ServerJob[], id: string): boolean {
  return jobs.some(
    (j) =>
      (j.kind === "restore" && j.state === "running") ||
      (j.then_restore === "pending" && j.restore_backup_id === id),
  );
}
