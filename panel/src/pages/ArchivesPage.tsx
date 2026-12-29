import { useState } from "react";
import { Clock, HardDrive, UserMinus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card } from "@/components/ui/card";
import { MessageLine } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { Pagination } from "@/components/Pagination";
import { RetryNote } from "@/components/RetryNote";
import { EmptyState, ErrorState, Loading, RefreshError } from "@/components/States";
import { api, humanizeError } from "@/lib/api";
import { backupReasonLabel } from "@/lib/backupReason";
import { serverNow } from "@/lib/clock";
import { AccessRoles } from "@/lib/domain";
import { formatAbsolute, formatBytes, formatRelative, isExpired } from "@/lib/format";
import { useAsync, useStepBackOnEmptyPage, type ActionMessage } from "@/lib/hooks";
import { canManageRole } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import type { BackupView } from "@/lib/types";
import { cn } from "@/lib/utils";
import { DeleteBackupButton, DownloadBackupButton, type ExportTarget } from "./backups/BackupRow";
import { BACKUP_PAGE_SIZE } from "./backups/backups.utils";
import { ExportProgress } from "./backups/ExportProgress";
import { RestoreControls, type RestoreTarget } from "./backups/RestoreControls";
import { useArchiveDownload } from "./backups/useArchiveDownload";

const CELL = "whitespace-nowrap md:px-3.5 md:py-2.5";

function serverLabel(s: { name: string; displayName?: string }): string {
  return s.displayName && s.displayName !== s.name ? `${s.displayName} (${s.name})` : s.name;
}

/** Administrators may restore into any server they manage, which leaves out protected ones; everyone else only into servers they own. */
async function restoreTargets(isAdmin: boolean): Promise<RestoreTarget[]> {
  const servers = isAdmin
    ? (await api.fleet()).filter((s) => !s.system && canManageRole(s.accessRole ?? AccessRoles.None))
    : (await api.myServers()).filter((s) => s.owned);
  return servers.map((s) => ({ name: s.name, label: serverLabel(s) }));
}

export function ArchivesPage() {
  const { t, i18n } = useTranslation("backups");
  const { isAdmin, loading: tierLoading } = useTier();
  const [page, setPage] = useState(1);
  const [msg, setMsg] = useState<ActionMessage | null>(null);
  const { exporting, download } = useArchiveDownload(setMsg);
  const listQ = useAsync(
    () => api.listBackups({ detached: true, limit: BACKUP_PAGE_SIZE, offset: (page - 1) * BACKUP_PAGE_SIZE }),
    [page],
    { keepPrevious: true },
  );
  const targetsQ = useAsync(
    () => (tierLoading ? Promise.resolve(null) : restoreTargets(isAdmin)),
    [tierLoading, isAdmin],
  );
  useStepBackOnEmptyPage(!listQ.loading && !!listQ.data && listQ.data.backups.length === 0 && page > 1, setPage);

  function handleDeleted(gone: boolean) {
    setMsg({ kind: "success", text: t(gone ? "delete_gone" : "deleted") });
    listQ.reload();
  }

  const now = serverNow();
  const locale = i18n.language;
  const archives = listQ.data?.backups ?? [];
  const total = listQ.data?.total ?? 0;

  function renderContent() {
    if (listQ.loading && !listQ.data) return <Loading />;
    if (listQ.error && !listQ.data) return <ErrorState error={listQ.error} onRetry={listQ.reload} />;
    if (archives.length === 0) return <EmptyState title={t("archives_empty_title")} hint={t("archives_empty_hint")} />;
    return (
      <>
        <Card className="overflow-hidden">
          <div className="overflow-x-auto">
            <table className="block w-full border-collapse text-xs md:table">
              <thead className="hidden md:table-header-group">
                <tr className="border-b border-border/60 bg-muted text-left text-[11px] text-muted-foreground">
                  <th className="px-3.5 py-2 font-normal">{t("col_server")}</th>
                  <th className="px-3.5 py-2 font-normal">{t("col_created")}</th>
                  <th className="px-3.5 py-2 font-normal">{t("col_size")}</th>
                  <th className="px-3.5 py-2 font-normal">{t("col_expires")}</th>
                  {isAdmin && <th className="px-3.5 py-2 font-normal">{t("col_owner")}</th>}
                  <th className="px-3.5 py-2 text-right font-normal">{t("col_actions")}</th>
                </tr>
              </thead>
              <tbody className="block divide-y divide-border/50 md:table-row-group">
                {archives.map((b) => (
                  <ArchiveRow
                    key={b.id}
                    b={b}
                    now={now}
                    locale={locale}
                    showOwner={isAdmin}
                    targets={targetsQ.data ?? undefined}
                    targetsError={targetsQ.error}
                    onRetryTargets={targetsQ.reload}
                    exporting={exporting}
                    onDownload={download}
                    onDeleted={handleDeleted}
                  />
                ))}
              </tbody>
            </table>
          </div>
        </Card>
        {total > BACKUP_PAGE_SIZE && (
          <Pagination page={page} pageSize={BACKUP_PAGE_SIZE} total={total} onChange={setPage} />
        )}
      </>
    );
  }

  return (
    <div className="space-y-4">
      <PageHeader title={t("archives_title")} subtitle={t("archives_subtitle")} />
      {!!listQ.error && !!listQ.data && <RefreshError error={listQ.error} />}
      {!!targetsQ.error && (
        <RetryNote message={t("restore_targets_failed", { reason: humanizeError(targetsQ.error) })} onRetry={targetsQ.reload} />
      )}
      {exporting && <ExportProgress />}
      {msg && <MessageLine kind={msg.kind} message={msg.text} />}
      {renderContent()}
    </div>
  );
}

function ArchiveRow({
  b,
  now,
  locale,
  showOwner,
  targets,
  targetsError,
  onRetryTargets,
  exporting,
  onDownload,
  onDeleted,
}: {
  b: BackupView;
  now: number;
  locale: string;
  showOwner: boolean;
  targets: RestoreTarget[] | undefined;
  targetsError: unknown;
  onRetryTargets: () => void;
  exporting: ExportTarget | null;
  onDownload: (id: string) => void;
  onDeleted: (gone: boolean) => void;
}) {
  const { t } = useTranslation("backups");
  const expired = isExpired(b.expires_at, now);

  function renderUses() {
    if (b.corrupt) {
      return (
        <span className="px-3 py-1.5 text-xs font-medium text-destructive/70" title={t("corrupt_hint")}>
          {t("corrupt_short")}
        </span>
      );
    }
    if (expired) return null;
    return (
      <>
        <RestoreControls
          backup={b}
          now={now}
          locale={locale}
          buttonVariant="outline"
          targets={targets}
          targetsError={targetsError}
          onRetryTargets={onRetryTargets}
        />
        <DownloadBackupButton id={b.id} exporting={exporting} onExport={() => onDownload(b.id)} />
      </>
    );
  }

  return (
    <tr className="flex flex-wrap items-center gap-x-4 gap-y-2 px-3.5 py-2.5 transition-colors hover:bg-accent/40 md:table-row md:p-0">
      <td className="w-full font-mono text-xs font-medium text-foreground md:w-auto md:px-3.5 md:py-2.5">{b.server_name}</td>
      <td className="md:px-3.5 md:py-2.5 md:whitespace-nowrap">
        <div className="flex flex-col gap-0.5">
          <span className="font-medium text-foreground" title={formatAbsolute(b.created_at, locale)}>
            {formatRelative(b.created_at, now, locale)}
          </span>
          <span className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
            <Clock className="h-3 w-3 shrink-0 text-muted-foreground/60" />
            <span>
              {backupReasonLabel(t, b.reason)} · {formatAbsolute(b.created_at, locale)}
            </span>
          </span>
        </div>
      </td>
      <td className={cn(CELL, "text-muted-foreground")}>
        <span className="flex items-center gap-1.5">
          <HardDrive className="h-3.5 w-3.5 shrink-0" />
          {formatBytes(b.size_bytes)}
        </span>
      </td>
      <td className={cn(CELL, expired ? "font-medium text-destructive" : "text-muted-foreground")}>
        {expired ? t("expired") : t("expires_in", { when: formatRelative(b.expires_at, now, locale) })}
      </td>
      {showOwner && (
        <td className={cn(CELL, "text-muted-foreground")}>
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
      <td className={cn(CELL, "ml-auto text-right")}>
        <div className="flex items-center justify-end gap-1">
          {renderUses()}
          <DeleteBackupButton backup={b} now={now} locale={locale} onDeleted={onDeleted} />
        </div>
      </td>
    </tr>
  );
}
