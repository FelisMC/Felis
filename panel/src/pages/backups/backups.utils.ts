import type { TFunction } from "i18next";
import { ServerPhase } from "@/lib/domain";
import { jobFailureText } from "@/lib/jobFailure";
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

/** jobReason explains a failed Job, in its own words when the reason is not a known one. */
export function jobReason(t: TFunction, job: ServerJob): string | undefined {
  if (job.dropped) return t(`job_dropped_${job.dropped}`);
  return jobFailureText(job.message ?? "", t) ?? job.message;
}

/** backupEnded reports whether a backup Job ended between two reads of the job list, including one that also began between them. */
export function backupEnded(before: readonly ServerJob[], now: readonly ServerJob[]): boolean {
  const isBackup = (j: ServerJob) => j.kind === "backup";
  const alreadyEnded = new Set(before.filter((j) => isBackup(j) && j.state !== "running").map((j) => j.name));
  const listed = new Set(now.map((j) => j.name));
  return (
    now.some((j) => isBackup(j) && j.state !== "running" && !alreadyEnded.has(j.name)) ||
    before.some((j) => isBackup(j) && j.state === "running" && !listed.has(j.name))
  );
}

/** Mirrors the backend delete gate: a running restore Job, or a safety snapshot whose restore has not started, may be reading the archive. */
export function restoreMayRead(jobs: ServerJob[], id: string): boolean {
  return jobs.some(
    (j) =>
      (j.kind === "restore" && j.state === "running") ||
      (j.then_restore === "pending" && j.restore_backup_id === id),
  );
}
