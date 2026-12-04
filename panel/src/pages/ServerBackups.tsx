import { useEffect, useRef, useState } from "react";
import { useParams } from "react-router-dom";
import { Archive, Clock, Download, Loader2, RotateCcw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { MessageLine } from "@/components/MessageLine";
import { pendingPower, shownPhase, startFailure } from "@/components/PhaseBadge";
import { Loading, ErrorState, EmptyState, NotYours, RefreshError } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { Pagination } from "@/components/Pagination";
import { api, humanizeError } from "@/lib/api";
import { awaitExport, saveDownload } from "@/lib/download";
import { useAsync, usePolling, STATUS_POLL_FAST_MS, STATUS_POLL_SLOW_MS } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import { canManageRole, canOperateRole, ownershipPending, resolveServerAccessRole } from "@/lib/ownership";
import { formatRelative, formatAbsolute } from "@/lib/format";
import { BackupRow, ChainNote, JobStateBadge, type ExportTarget } from "./backups/BackupRow";

const BACKUP_PAGE_SIZE = 20;

function worldExportTitle(
  t: (key: string) => string,
  exporting: { kind: string } | null,
  phase: string,
  worldBusy: boolean,
): string | undefined {
  if (exporting?.kind === "backup") return t("export_another");
  if (exporting) return undefined;
  if (phase !== "Stopped") return t("export_requires_stopped");
  return t(worldBusy ? "export_world_busy" : "export_world_hint");
}

function liveBackupTitle(
  t: (key: string) => string,
  backupReady: boolean,
  worldBusy: boolean,
  phase: string,
): string | undefined {
  if (!backupReady) return t("backup_requires_settled");
  if (worldBusy) return t("backup_world_busy");
  if (phase === "Running") return t("backup_live_hint");
  if (phase === "Hibernated") return t("backup_hibernated_hint");
  return undefined;
}

function backupJobIcon(kind: string) {
  if (kind === "restore") return <RotateCcw className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />;
  if (kind === "export_world" || kind === "export_backup" || kind === "export_files") {
    return <Download className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />;
  }
  return <Archive className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />;
}

const JOB_KIND_KEY: Record<string, string> = {
  restore: "job_restore",
  export_world: "job_export_world",
  export_backup: "job_export_backup",
  export_files: "job_export_files",
};

function backupJobLabel(t: (key: string) => string, j: { kind: string; then_restore?: string | boolean; scheduled?: boolean }): string {
  if (j.kind === "backup") {
    if (j.then_restore) return t("job_pre_restore");
    return t(j.scheduled ? "job_scheduled" : "job_backup");
  }
  const key = JOB_KIND_KEY[j.kind];
  return key ? t(key) : j.kind;
}

export function ServerBackups() {
  const { name = "" } = useParams();
  const { t, i18n } = useTranslation("backups");
  const { isAdmin, loading: tierLoading } = useTier();
  const statusQ = useAsync(() => api.status(name), [name]);
  const moving =
    !!statusQ.data &&
    (statusQ.data.phase === "Starting" ||
      statusQ.data.phase === "Stopping" ||
      statusQ.data.phase === "Hibernating" ||
      pendingPower(statusQ.data) !== null ||
      startFailure(statusQ.data) === "retrying");
  usePolling(statusQ.reload, moving ? STATUS_POLL_FAST_MS : STATUS_POLL_SLOW_MS);
  const mineQ = useAsync(
    () => (isAdmin ? Promise.resolve([]) : api.myServers()),
    [isAdmin, name],
  );
  const [page, setPage] = useState(1);
  useEffect(() => setPage(1), [name]);
  const pending = ownershipPending(tierLoading, isAdmin, mineQ.data, mineQ.error);
  const accessRole = statusQ.data ? resolveServerAccessRole(isAdmin, statusQ.data, mineQ.data, name) : "none";
  const canOperate = canOperateRole(accessRole);
  const canManage = canManageRole(accessRole);

  const backupsQ = useAsync(
    () => (canOperate ? api.listBackups({ server: name, limit: BACKUP_PAGE_SIZE, offset: (page - 1) * BACKUP_PAGE_SIZE }) : Promise.resolve({ backups: [], total: 0 })),
    [name, page, canOperate],
    { keepPrevious: true },
  );
  // Deleting the last row of a later page steps back to a page that still has backups.
  const pageEmpty = !backupsQ.loading && !!backupsQ.data && backupsQ.data.backups.length === 0 && page > 1;
  useEffect(() => {
    if (pageEmpty) setPage((p) => Math.max(1, p - 1));
  }, [pageEmpty]);

  // Job history is read only for callers allowed to operate this server.
  const jobsQ = useAsync(
    () => (canOperate ? api.serverJobs(name) : Promise.resolve([])),
    [name, canOperate],
  );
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
  const [backupMsg, setBackupMsg] = useState<{ kind: "success" | "error"; text: string } | null>(null);

  // A stopped world is archived as is, a running one live; a starting or stopping server waits.
  async function handleBackupNow() {
    if (backingUp) return;
    setBackingUp(true);
    setBackupMsg(null);
    try {
      await api.backupNow(name);
      setBackupMsg({ kind: "success", text: t("backup_started") });
      jobsQ.reload();
    } catch (e: any) {
      setBackupMsg({
        kind: "error",
        text: e && e.code === "not_stopped" ? t("backup_requires_settled") : humanizeError(e),
      });
    } finally {
      setBackingUp(false);
    }
  }

  function handleDeleted(gone: boolean) {
    setBackupMsg({ kind: "success", text: t(gone ? "delete_gone" : "deleted") });
    backupsQ.reload();
  }

  // The ref guards a second click landing before the render that disables the buttons.
  const [exporting, setExporting] = useState<ExportTarget | null>(null);
  const exportRun = useRef(false);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  // The POST answers a one-time ticket; awaitExport polls until felis-api holds the archive, then the browser fetches it as a link.
  async function runExport(target: ExportTarget) {
    if (exportRun.current) return;
    exportRun.current = true;
    setExporting(target);
    setBackupMsg(null);
    try {
      const tk =
        target.kind === "world" ? await api.startWorldExport(name) : await api.startBackupExport(name, target.id);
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
    } catch (e: any) {
      if (!alive.current) return;
      setBackupMsg({
        kind: "error",
        text:
          target.kind === "world" && e && e.code === "not_stopped" ? t("export_requires_stopped") : humanizeError(e),
      });
    } finally {
      exportRun.current = false;
      if (alive.current) {
        setExporting(null);
        jobsQ.reload();
      }
    }
  }


  if (statusQ.loading && !statusQ.data) {
    return (
      <>
        <Loading />
      </>
    );
  }
  if (statusQ.error && !statusQ.data) {
    return (
      <>
        <ErrorState error={statusQ.error} onRetry={statusQ.reload} />
      </>
    );
  }
  if (!statusQ.data) return null;

  const now = Date.now();
  const locale = i18n.language;
  const all = [...(backupsQ.data?.backups ?? [])]
    .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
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
              disabled={exporting !== null || phase !== "Stopped" || worldBusy}
              title={worldExportTitle(t, exporting, phase, worldBusy)}
            >
              {exporting?.kind === "world" ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <Download className="h-4 w-4" />
              )}
              {exporting?.kind === "world" ? t("export_preparing") : t("export_world")}
            </Button>
          )}
          {canOperate && (
            <Button
              size="sm"
              variant="outline"
              onClick={handleBackupNow}
              disabled={backingUp || !backupReady || worldBusy}
              title={liveBackupTitle(t, backupReady, worldBusy, phase)}
            >
              {backingUp ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <Archive className="h-4 w-4" />
              )}
              {backingUp ? t("backup_in_progress") : t("backup_now")}
            </Button>
          )}
        </div>
      }
    />
  );

  function renderBackupsTable() {
    if (backupsQ.loading && !backupsQ.data) return <Loading />;
    if (backupsQ.error) return <ErrorState error={backupsQ.error} onRetry={backupsQ.reload} />;
    if (all.length === 0) return <EmptyState title={t("empty_title")} hint={t("empty_hint")} />;
    return (
      <>
        <Card className="overflow-hidden">
          <div className="overflow-x-auto">
            <table className="block w-full border-collapse text-xs md:table">
              <thead className="hidden md:table-header-group">
                <tr className="border-b border-border/60 bg-muted text-left text-[11px] text-muted-foreground">
                  <th className="px-3.5 py-2 font-normal">{t("col_created")}</th>
                  <th className="px-3.5 py-2 font-normal">{t("col_size")}</th>
                  <th className="px-3.5 py-2 font-normal">{t("col_expires")}</th>
                  {isAdmin && <th className="px-3.5 py-2 font-normal">{t("col_owner")}</th>}
                  {canManage && <th className="px-3.5 py-2 text-right font-normal">{t("col_actions")}</th>}
                </tr>
              </thead>
              <tbody className="block divide-y divide-border/50 md:table-row-group">
                {all.map((b) => (
                  <BackupRow
                    key={b.id}
                    b={b}
                    isLatest={b.id === latestID}
                    now={now}
                    locale={locale}
                    showOwner={isAdmin}
                    canManage={canManage}
                    serverName={name}
                    jobs={jobsQ.data ?? []}
                    only={total === 1}
                    exporting={exporting}
                    onReloadStatus={() => {
                      statusQ.reload();
                      jobsQ.reload();
                    }}
                    onDeleted={handleDeleted}
                    onExport={runExport}
                  />
                ))}
              </tbody>
            </table>
          </div>
        </Card>

        {total > BACKUP_PAGE_SIZE && (
          <Pagination page={page} pageSize={BACKUP_PAGE_SIZE} total={total} onChange={setPage} />
        )}

        <Card className="border-dashed bg-transparent">
          <CardContent className="text-xs text-muted-foreground">
            {t("history_note")}
          </CardContent>
        </Card>
      </>
    );
  }

  function renderJobList() {
    if (jobsQ.error) return <ErrorState error={jobsQ.error} onRetry={jobsQ.reload} />;
    const jobs = jobsQ.data ?? [];
    return (
      <Card className="overflow-hidden">
        <CardHeader className="flex-row items-center gap-2">
          <Clock className="h-3.5 w-3.5 text-muted-foreground" />
          <CardTitle>{t("jobs_title")}</CardTitle>
        </CardHeader>
        <CardContent className="py-2.5">
          {jobs.length === 0 ? (
            <p className="py-1 text-xs text-muted-foreground">{t("jobs_empty")}</p>
          ) : (
            <ul className="divide-y divide-border/50">
              {jobs.map((j) => {
                const at = j.started_at || j.finished_at;
                return (
                  <li key={j.name} className="flex items-start justify-between gap-3 py-2.5">
                    <div className="flex min-w-0 items-center gap-2">
                      {backupJobIcon(j.kind)}
                      <span className="text-sm">{backupJobLabel(t, j)}</span>
                      {at && (
                        <span className="text-xs text-muted-foreground" title={formatAbsolute(at, locale)}>
                          {formatRelative(at, now, locale)}
                        </span>
                      )}
                    </div>
                    <div className="flex min-w-0 flex-col items-end gap-0.5">
                      <JobStateBadge state={j.state} />
                      {j.state === "failed" && j.message && (
                        <span className="max-w-[22rem] truncate text-xs text-destructive" title={j.message}>
                          {j.message}
                        </span>
                      )}
                      {j.then_restore && <ChainNote job={j} />}
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </CardContent>
      </Card>
    );
  }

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
            <p>{t(exporting.kind === "world" ? "export_progress_world" : "export_progress_backup")}</p>
          </div>
        )}
        {backupMsg && <MessageLine kind={backupMsg.kind} message={backupMsg.text} />}
        <p className="text-xs text-muted-foreground">{t("subtitle")}</p>
        {renderBackupsTable()}
        {/* Job history: failed jobs stay visible with their message. */}
        {renderJobList()}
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
