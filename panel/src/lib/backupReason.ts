import type { TFunction } from "i18next";

const BACKUP_REASON_KEY: Record<string, string> = {
  inactive_15d: "reason_inactive",
  released: "reason_released",
  manual: "reason_manual",
  pre_restore: "reason_pre_restore",
  scheduled: "reason_scheduled",
  task: "reason_task",
  replica: "reason_replica",
  migration: "reason_migration",
};

/** t is bound to the "backups" namespace. */
export function backupReasonLabel(t: TFunction, reason: string): string {
  const key = BACKUP_REASON_KEY[reason];
  return key ? t(key) : t("reason_label", { reason });
}
