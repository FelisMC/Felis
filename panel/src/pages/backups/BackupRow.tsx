import { useState } from "react";
import { AlertTriangle, CheckCircle2, Clock, Download, HardDrive, Loader2, ShieldCheck, ShieldX, Trash2, UserMinus, XCircle } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { api, errorCode } from "@/lib/api";
import { formatBytes, formatRelative, formatAbsolute, isExpired } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { BackupView, ServerJob } from "@/lib/types";
import { RestoreControls } from "./RestoreControls";

const CELL = "whitespace-nowrap md:px-3.5 md:py-2.5";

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

/** `isLatest` marks the backup a restore with no pick recovers: the newest non-corrupt one. */
export function BackupRow({
  b,
  isLatest,
  now,
  locale,
  showOwner,
  canManage,
  canRestore,
  serverName,
  jobs,
  only,
  exporting,
  onReloadStatus,
  onDeleted,
  onExport,
}: {
  b: BackupView;
  isLatest: boolean;
  now: number;
  locale: string;
  showOwner?: boolean;
  canManage: boolean;
  canRestore: boolean;
  serverName: string;
  jobs: ServerJob[];
  only: boolean;
  exporting: ExportTarget | null;
  onReloadStatus: () => void;
  onDeleted: (gone: boolean) => void;
  onExport: (target: ExportTarget) => void;
}) {
  const { t } = useTranslation("backups");
  const expired = isExpired(b.expires_at, now);
  const reasonLabel = backupReasonLabel(t, b.reason);

  function renderManageActions() {
    if (b.corrupt) {
      return (
        <span className="text-xs text-destructive/70 font-medium px-3 py-1.5">
          {t("corrupt_short")}
        </span>
      );
    }
    if (!expired) {
      return (
        <>
          {canRestore && (
            <RestoreControls
              serverName={serverName}
              backup={b}
              now={now}
              locale={locale}
              onReloadStatus={onReloadStatus}
              buttonVariant="outline"
            />
          )}
          <DownloadBackupButton id={b.id} exporting={exporting} onExport={onExport} />
        </>
      );
    }
    return (
      <span className="text-xs text-muted-foreground/40 font-medium px-3 py-1.5">
        {t("expired")}
      </span>
    );
  }

  return (
    <tr className="flex flex-wrap items-center gap-x-4 gap-y-2 px-3.5 py-2.5 transition-colors hover:bg-accent/40 md:table-row md:p-0">
      <td className="w-full md:w-auto md:px-3.5 md:py-2.5 md:whitespace-nowrap">
        <div className="flex flex-col gap-0.5">
          <div className="flex items-center gap-2">
            <span
              className="text-xs font-medium text-foreground"
              title={formatAbsolute(b.created_at, locale)}
            >
              {formatRelative(b.created_at, now, locale)}
            </span>
            {isLatest && (
              <span className="inline-flex items-center rounded border border-primary/25 bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-primary">
                {t("latest_title")}
              </span>
            )}
          </div>
          <div className="text-[11px] text-muted-foreground flex items-center gap-1.5">
            <Clock className="h-3 w-3 text-muted-foreground/60 shrink-0" />
            <span>{reasonLabel}</span>
          </div>
          <IntegrityNote b={b} now={now} locale={locale} />
        </div>
      </td>
      <td className={cn(CELL, "text-muted-foreground")}>
        <span className="flex items-center gap-1.5">
          <HardDrive className="h-3.5 w-3.5 shrink-0" />
          {formatBytes(b.size_bytes)}
        </span>
      </td>
      <td className={CELL}>
        <span className={cn("text-muted-foreground", expired && "font-medium text-destructive")}>
          {expired ? t("expired") : t("expires_in", { when: formatRelative(b.expires_at, now, locale) })}
        </span>
      </td>
      {showOwner && (
        <td className={cn(CELL, "min-w-0 text-muted-foreground")}>
          {b.former_owner ? (
            <span className="flex items-center gap-1">
              <UserMinus className="h-3 w-3 shrink-0" />
              {b.former_owner_name || b.former_owner}
            </span>
          ) : (
            <span className="text-muted-foreground/30">—</span>
          )}
        </td>
      )}
      {canManage && (
        <td className={cn(CELL, "ml-auto text-right")}>
          <div className="flex items-center justify-end gap-1">
            {renderManageActions()}
            <DeleteBackupButton
              backup={b}
              now={now}
              locale={locale}
              only={only}
              busy={restoreMayRead(jobs, b.id)}
              onDeleted={onDeleted}
            />
          </div>
        </td>
      )}
    </tr>
  );
}

/** Mirrors the backend delete gate: a running restore Job, or a safety snapshot whose restore has not started, may be reading the archive. */
function restoreMayRead(jobs: ServerJob[], id: string): boolean {
  return jobs.some(
    (j) =>
      (j.kind === "restore" && j.state === "running") ||
      (j.then_restore === "pending" && j.restore_backup_id === id),
  );
}

export type ExportTarget = { kind: "world" } | { kind: "backup"; id: string };

/** The page prepares one download at a time (felis-api allows one per person). */
function DownloadBackupButton({
  id,
  exporting,
  onExport,
}: {
  id: string;
  exporting: ExportTarget | null;
  onExport: (target: ExportTarget) => void;
}) {
  const { t } = useTranslation("backups");
  const mine = exporting?.kind === "backup" && exporting.id === id;
  // A disabled button takes no pointer events, so the reason sits on a wrapper.
  return (
    <span title={exporting && !mine ? t("export_another") : undefined}>
      <Button
        variant="ghost"
        size="icon"
        className="h-7 w-7 text-muted-foreground hover:border-primary/30 hover:bg-primary/10 hover:text-primary"
        onClick={() => onExport({ kind: "backup", id })}
        disabled={exporting !== null}
        aria-label={t("download_btn")}
        title={t("download_btn")}
      >
        {mine ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
      </Button>
    </span>
  );
}

/** Waits while a restore may be reading the archive (the API would refuse with 409). */
export function DeleteBackupButton({
  backup,
  now,
  locale,
  only = false,
  busy = false,
  onDeleted,
}: {
  backup: BackupView;
  now: number;
  locale: string;
  only?: boolean;
  busy?: boolean;
  onDeleted: (gone: boolean) => void;
}) {
  const { t } = useTranslation("backups");
  const [open, setOpen] = useState(false);
  const archive = backup.reason === "inactive_15d" || backup.reason === "released";

  async function confirmDelete() {
    try {
      await api.deleteBackup(backup.id);
    } catch (e) {
      const code = errorCode(e);
      if (code === "no_backup") {
        onDeleted(true);
        return;
      }
      if (code === "restore_in_progress") throw new Error(t("delete_restore_busy"));
      throw e;
    }
    onDeleted(false);
  }

  // A disabled button takes no pointer events, so the reason sits on a wrapper.
  return (
    <>
      <span title={busy ? t("delete_restore_busy") : undefined}>
        <Button
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground hover:border-destructive/30 hover:bg-destructive/10 hover:text-destructive"
          onClick={() => setOpen(true)}
          disabled={busy}
          aria-label={t("delete_btn")}
          title={t("delete_btn")}
        >
          <Trash2 className="h-3.5 w-3.5" />
        </Button>
      </span>
      <ConfirmDialog
        open={open}
        onOpenChange={setOpen}
        title={t("delete_title")}
        description={
          <>
            {t("delete_confirm", {
              relative: formatRelative(backup.created_at, now, locale),
              absolute: formatAbsolute(backup.created_at, locale),
              size: formatBytes(backup.size_bytes),
            })}
            {(archive || only) && (
              <span className="mt-3 flex items-start gap-2 rounded-md border border-amber-500/30 bg-amber-500/5 p-3 text-amber-700 dark:text-amber-400">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                <span className="flex flex-col gap-1">
                  {archive && <span>{t("delete_archive_warning")}</span>}
                  {only && <span>{t("delete_only_warning")}</span>}
                </span>
              </span>
            )}
            <span className="mt-3 block text-xs">{t("delete_cleanup_note")}</span>
          </>
        }
        confirmLabel={t("delete_confirm_yes")}
        onConfirm={confirmDelete}
      />
    </>
  );
}

function IntegrityNote({ b, now, locale }: { b: BackupView; now: number; locale: string }) {
  const { t } = useTranslation("backups");
  const skipped = b.skipped_entries ?? 0;
  if (!b.corrupt && !b.verified_at && skipped === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px]">
      {b.corrupt ? (
        <span
          className="inline-flex items-center gap-1 font-medium text-destructive"
          title={t("corrupt_hint")}
        >
          <ShieldX className="h-3 w-3 shrink-0" />
          {t("corrupt_badge")}
        </span>
      ) : (
        b.verified_at && (
          <span
            className="inline-flex items-center gap-1 text-muted-foreground"
            title={formatAbsolute(b.verified_at, locale)}
          >
            <ShieldCheck className="h-3 w-3 shrink-0 text-emerald-500/80" />
            {t("verified_at", { when: formatRelative(b.verified_at, now, locale) })}
          </span>
        )
      )}
      {skipped > 0 && (
        <span
          className="inline-flex items-center gap-1 text-amber-600 dark:text-amber-500"
          title={t("skipped_entries_hint")}
        >
          <AlertTriangle className="h-3 w-3 shrink-0" />
          {t("skipped_entries", { count: skipped })}
        </span>
      )}
    </div>
  );
}

/** States are "running" | "succeeded" | "failed"; an unknown state is shown verbatim. */
export function JobStateBadge({ state }: { state: string }) {
  const { t } = useTranslation("backups");
  if (state === "running") {
    return (
      <span className="inline-flex items-center gap-1 rounded-md bg-sky-500/10 px-1.5 py-0.5 text-[10px] font-medium text-sky-500 ring-1 ring-inset ring-sky-500/20">
        <Loader2 className="h-3 w-3 animate-spin" />
        {t("job_running")}
      </span>
    );
  }
  if (state === "succeeded") {
    return (
      <span className="inline-flex items-center gap-1 rounded-md bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium text-emerald-500 ring-1 ring-inset ring-emerald-500/20">
        <CheckCircle2 className="h-3 w-3" />
        {t("job_succeeded")}
      </span>
    );
  }
  if (state === "failed") {
    return (
      <span className="inline-flex items-center gap-1 rounded-md bg-destructive/10 px-1.5 py-0.5 text-[10px] font-medium text-destructive ring-1 ring-inset ring-destructive/20">
        <XCircle className="h-3 w-3" />
        {t("job_failed")}
      </span>
    );
  }
  return <span className="text-[10px] font-medium text-muted-foreground">{state}</span>;
}

/** Outcome of the restore chained behind a safety snapshot (a backup job carrying then_restore). */
export function ChainNote({ job }: { job: ServerJob }) {
  const { t } = useTranslation("backups");
  if (job.state === "failed") return null;
  if (job.then_restore === "pending") {
    return (
      <span className="text-xs text-muted-foreground">
        {job.state === "running" ? t("chain_pending") : t("chain_starting")}
      </span>
    );
  }
  if (job.then_restore === "started") {
    return <span className="text-xs text-muted-foreground">{t("chain_started")}</span>;
  }
  if (job.then_restore === "abandoned") {
    const known = ["snapshot_failed", "not_configured", "server_gone", "server_started", "restore_busy"];
    const reason = job.then_restore_reason;
    let text = t("chain_abandoned");
    if (reason && known.includes(reason)) {
      text = t(`chain_abandoned_${reason}`);
    } else if (job.message) {
      text = t("chain_abandoned_because", { reason: job.message });
    }
    return (
      <span
        className="max-w-[22rem] truncate text-xs text-amber-600 dark:text-amber-500"
        title={text}
      >
        {text}
      </span>
    );
  }
  return null;
}

