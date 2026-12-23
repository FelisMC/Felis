import { useEffect, useRef, useState } from "react";
import { useParams } from "react-router-dom";
import { Archive, Download, Info, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { MessageLine } from "@/components/MessageLine";
import { pendingPower, shownPhase, startFailure } from "@/components/phase.utils";
import { ErrorState, Loading, NotYours, RefreshError } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { api, errorCode, humanizeError } from "@/lib/api";
import { awaitExport, saveDownload } from "@/lib/download";
import {
  STATUS_POLL_FAST_MS,
  STATUS_POLL_SLOW_MS,
  useAsync,
  usePolling,
  useStepBackOnEmptyPage,
  type ActionMessage,
} from "@/lib/hooks";
import { canManageRole, canOperateRole, loginOwnerOnly, ownershipPending, resolveServerAccessRole } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import type { BackupView } from "@/lib/types";
import { BackupJobHistoryCard } from "./backups/BackupJobHistoryCard";
import type { ExportTarget } from "./backups/BackupRow";
import { BackupsTableCard } from "./backups/BackupsTableCard";
import { BACKUP_PAGE_SIZE, liveBackupTitle, worldExportTitle } from "./backups/backups.utils";

const PACK_POLL_MS = 3000;
const PACK_UNSEEN_LIMIT = 10;

class PackFailed extends Error {
  constructor(readonly reason?: string) {
    super(reason ?? "backup failed");
  }
}

function exportError(t: (key: string, opts?: Record<string, unknown>) => string, target: ExportTarget, e: unknown): string {
  if (e instanceof PackFailed) return e.reason ? t("export_failed_because", { reason: e.reason }) : t("export_failed");
  const code = errorCode(e);
  if (target.kind === "world" && code === "backup_cooldown") return t("export_world_cooldown");
  if (target.kind === "world" && code === "not_stopped") return t("backup_requires_settled");
  return humanizeError(e);
}

export function ServerBackups() {
  const { name = "" } = useParams();
  const { t, i18n } = useTranslation("backups");
  const { isAdmin, isOwner, loading: tierLoading } = useTier();
  const restoreLocked = loginOwnerOnly(name, isOwner);
  const statusQ = useAsync(() => api.status(name), [name]);
  const moving =
    !!statusQ.data &&
    (statusQ.data.phase === "Starting" ||
      statusQ.data.phase === "Stopping" ||
      statusQ.data.phase === "Hibernating" ||
      pendingPower(statusQ.data) !== null ||
      startFailure(statusQ.data) === "retrying");
  usePolling(statusQ.reload, moving ? STATUS_POLL_FAST_MS : STATUS_POLL_SLOW_MS);
  const mineQ = useAsync(() => (isAdmin ? Promise.resolve([]) : api.myServers()), [isAdmin, name]);
  const [page, setPage] = useState(1);
  useEffect(() => setPage(1), [name]);
  const pending = ownershipPending(tierLoading, isAdmin, mineQ.data, mineQ.error);
  const accessRole = statusQ.data ? resolveServerAccessRole(isAdmin, statusQ.data, mineQ.data, name) : "none";
  const canOperate = canOperateRole(accessRole);
  const canManage = canManageRole(accessRole);

  const backupsQ = useAsync(
    () =>
      canOperate
        ? api.listBackups({ server: name, limit: BACKUP_PAGE_SIZE, offset: (page - 1) * BACKUP_PAGE_SIZE })
        : Promise.resolve({ backups: [], total: 0 }),
    [name, page, canOperate],
    { keepPrevious: true },
  );
  useStepBackOnEmptyPage(!backupsQ.loading && !!backupsQ.data && backupsQ.data.backups.length === 0 && page > 1, setPage);

  // Job history is read only for callers allowed to operate this server.
  const jobsQ = useAsync(() => (canOperate ? api.serverJobs(name) : Promise.resolve([])), [name, canOperate]);
  useEffect(() => {
    if (!(jobsQ.data ?? []).some((j) => j.state === "running" || j.then_restore === "pending")) return;
    const id = setInterval(jobsQ.reload, 5000);
    return () => clearInterval(id);
  }, [jobsQ.data, jobsQ.reload]);
  const runningBackups = useRef<Set<string>>(new Set());
  const reloadBackups = backupsQ.reload;
  useEffect(() => {
    const now = new Set(
      (jobsQ.data ?? []).filter((j) => j.kind === "backup" && j.state === "running").map((j) => j.name),
    );
    const finished = [...runningBackups.current].some((n) => !now.has(n));
    runningBackups.current = now;
    if (finished) reloadBackups();
  }, [jobsQ.data, reloadBackups]);

  const [backingUp, setBackingUp] = useState(false);
  const [backupMsg, setBackupMsg] = useState<ActionMessage | null>(null);

  // Stopped worlds archive as-is, running worlds archive live, and settling phases remain disabled.
  async function handleBackupNow() {
    if (backingUp) return;
    setBackingUp(true);
    setBackupMsg(null);
    try {
      await api.backupNow(name);
      setBackupMsg({ kind: "success", text: t("backup_started") });
      jobsQ.reload();
    } catch (e) {
      setBackupMsg({
        kind: "error",
        text: errorCode(e) === "not_stopped" ? t("backup_requires_settled") : humanizeError(e),
      });
    } finally {
      setBackingUp(false);
    }
  }

  function handleDeleted(gone: boolean) {
    setBackupMsg({ kind: "success", text: t(gone ? "delete_gone" : "deleted") });
    backupsQ.reload();
  }

  // The ref blocks duplicate clicks before the disabled button state commits.
  const [exporting, setExporting] = useState<ExportTarget | null>(null);
  const exportRun = useRef(false);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  const [packing, setPacking] = useState(false);

  // packWorld takes a fresh backup and resolves with it once its Job has recorded it, so the download never holds the world.
  async function packWorld(): Promise<BackupView | null> {
    const [jobsBefore, latestBefore] = await Promise.all([
      api.serverJobs(name),
      api.listBackups({ server: name, limit: 1 }),
    ]);
    const known = new Set(jobsBefore.filter((j) => j.kind === "backup").map((j) => j.name));
    const previous = latestBefore.backups[0]?.id;
    await api.backupNow(name);
    jobsQ.reload();
    let unseen = 0;
    while (alive.current) {
      await new Promise((resolve) => setTimeout(resolve, PACK_POLL_MS));
      const job = (await api.serverJobs(name)).find((j) => j.kind === "backup" && !known.has(j.name));
      if (job?.state === "failed") throw new PackFailed(job.message);
      if (job?.state === "running") continue;
      const latest = (await api.listBackups({ server: name, limit: 1 })).backups[0];
      if (latest && latest.id !== previous) return latest;
      if (!job && ++unseen >= PACK_UNSEEN_LIMIT) throw new PackFailed();
    }
    return null;
  }

  async function runExport(target: ExportTarget) {
    if (exportRun.current) return;
    exportRun.current = true;
    setExporting(target);
    setBackupMsg(null);
    try {
      let backupID = target.kind === "backup" ? target.id : "";
      if (target.kind === "world") {
        setPacking(true);
        const packed = await packWorld();
        if (!packed) return;
        setPacking(false);
        backupID = packed.id;
      }
      const tk = await api.startBackupExport(name, backupID);
      jobsQ.reload();
      const s = await awaitExport(tk.ticket, () => alive.current);
      if (s === null) return;
      if (s.state === "failed") {
        setBackupMsg({
          kind: "error",
          text: s.message ? t("export_failed_because", { reason: s.message }) : t("export_failed"),
        });
        return;
      }
      saveDownload(await api.exportDownloadURL(tk.ticket), tk.filename);
      setBackupMsg({
        kind: "success",
        text: t(target.kind === "world" ? "export_started_world" : "export_started_backup", { filename: tk.filename }),
      });
    } catch (e) {
      if (!alive.current) return;
      setBackupMsg({ kind: "error", text: exportError(t, target, e) });
    } finally {
      exportRun.current = false;
      if (alive.current) {
        setExporting(null);
        setPacking(false);
        jobsQ.reload();
      }
    }
  }

  if (statusQ.loading && !statusQ.data) return <Loading />;
  if (statusQ.error && !statusQ.data) return <ErrorState error={statusQ.error} onRetry={statusQ.reload} />;
  if (!statusQ.data) return null;

  const now = Date.now();
  const locale = i18n.language;
  const all = [...(backupsQ.data?.backups ?? [])].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
  const total = backupsQ.data?.total ?? 0;
  const latestID = page === 1 ? all.find((b) => !b.corrupt)?.id : undefined;
  // Gate by desired state as well as phase and world holders; backup downloads do not hold the world.
  const phase = shownPhase(statusQ.data);
  const backupReady = phase === "Stopped" || phase === "Hibernated" || (phase === "Running" && !!statusQ.data?.ready);
  const worldBusy = (jobsQ.data ?? []).some(
    (j) => (j.state === "running" && j.kind !== "export_backup") || j.then_restore === "pending",
  );

  const header = (
    <TabHeader
      description={t("servers:backups_link_desc")}
      actions={
        <div className="flex items-center gap-2">
          {canManage && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => runExport({ kind: "world" })}
              disabled={exporting !== null || backingUp || !backupReady || worldBusy}
              title={worldExportTitle(t, { exporting, backupReady, worldBusy })}
            >
              {exporting?.kind === "world" ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
              {exporting?.kind === "world" ? t("export_preparing") : t("export_world")}
            </Button>
          )}
          {canOperate && (
            <Button
              size="sm"
              variant="outline"
              onClick={handleBackupNow}
              disabled={backingUp || !backupReady || worldBusy}
              title={liveBackupTitle(t, { backupReady, worldBusy, phase })}
            >
              {backingUp ? <Loader2 className="h-4 w-4 animate-spin" /> : <Archive className="h-4 w-4" />}
              {backingUp ? t("backup_in_progress") : t("backup_now")}
            </Button>
          )}
        </div>
      }
    />
  );

  function renderBackupsContent() {
    if (pending) return <Loading />;
    if (mineQ.error) return <ErrorState error={mineQ.error} onRetry={mineQ.reload} />;
    if (!canOperate) return <NotYours title={t("not_yours_title")} body={t("not_yours_body")} />;
    return (
      <div className="space-y-4">
        {exporting && (
          <div
            role="status"
            className="flex items-center gap-2 rounded-md border border-sky-500/20 bg-sky-500/10 p-3 text-sm text-sky-600 dark:text-sky-400"
          >
            <Loader2 className="h-4 w-4 shrink-0 animate-spin" />
            <p>{t(packing ? "export_progress_world" : "export_progress_backup")}</p>
          </div>
        )}
        {backupMsg && <MessageLine kind={backupMsg.kind} message={backupMsg.text} />}
        {canManage && restoreLocked && (
          <p role="status" className="flex items-start gap-2 text-xs text-muted-foreground">
            <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            {t("restore_owner_only")}
          </p>
        )}
        <BackupsTableCard
          loading={backupsQ.loading}
          hasData={!!backupsQ.data}
          error={backupsQ.error}
          backups={all}
          total={total}
          page={page}
          latestID={latestID}
          now={now}
          locale={locale}
          isAdmin={isAdmin}
          canManage={canManage}
          canRestore={!restoreLocked}
          serverName={name}
          jobs={jobsQ.data ?? []}
          exporting={exporting}
          onRetry={backupsQ.reload}
          onPageChange={setPage}
          onReloadStatus={() => {
            statusQ.reload();
            jobsQ.reload();
          }}
          onDeleted={handleDeleted}
          onExport={runExport}
        />
        <BackupJobHistoryCard
          jobs={jobsQ.data ?? []}
          error={jobsQ.error}
          now={now}
          locale={locale}
          onRetry={jobsQ.reload}
        />
      </div>
    );
  }

  return (
    <>
      {header}
      {!!statusQ.error && <RefreshError error={statusQ.error} className="mb-4" />}
      {renderBackupsContent()}
    </>
  );
}
