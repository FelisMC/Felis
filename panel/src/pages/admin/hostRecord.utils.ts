import type { TFunction } from "i18next";
import type { DBBackupLabel } from "@/lib/types";

const DB_BACKUP_LABEL_KEY: Record<DBBackupLabel, string> = {
  daily: "admin:dbbackup_label_daily",
  "pre-migrate": "admin:dbbackup_label_pre_migrate",
  "pre-restore": "admin:dbbackup_label_pre_restore",
  offsite: "admin:dbbackup_label_offsite",
  manual: "admin:dbbackup_label_manual",
};

/** dbBackupLabel names a bundle's kind; an unknown kind keeps its raw name. */
export function dbBackupLabel(label: string, t: TFunction): string {
  return label in DB_BACKUP_LABEL_KEY ? t(DB_BACKUP_LABEL_KEY[label as DBBackupLabel]) : label;
}

export type RecordState = "loading" | "error" | "never" | "stale" | "ok";

/** recordState reads a host-written record fetch: loading, failed, absent, stale or fresh. */
export function recordState(data: { stale: boolean } | null, error: unknown, hasRecord: boolean): RecordState {
  if (!data) return error ? "error" : "loading";
  if (!hasRecord) return "never";
  return data.stale ? "stale" : "ok";
}
