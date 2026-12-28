import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Pagination } from "@/components/Pagination";
import { EmptyState, ErrorState, Loading, RefreshError } from "@/components/States";
import { isExpired } from "@/lib/format";
import type { BackupView, ServerJob } from "@/lib/types";
import { BackupRow, type ExportTarget } from "./BackupRow";
import { BACKUP_PAGE_SIZE } from "./backups.utils";

interface BackupsTableCardProps {
  loading: boolean;
  hasData: boolean;
  error: unknown;
  backups: BackupView[];
  total: number;
  page: number;
  latestID: string | undefined;
  now: number;
  locale: string;
  isAdmin: boolean;
  canManage: boolean;
  canRestore: boolean;
  serverName: string;
  jobs: ServerJob[];
  exporting: ExportTarget | null;
  onRetry: () => void;
  onPageChange: (next: number) => void;
  onReloadStatus: () => void;
  onDeleted: (gone: boolean) => void;
  onExport: (target: ExportTarget) => void;
}

export function BackupsTableCard({
  loading,
  hasData,
  error,
  backups,
  total,
  page,
  latestID,
  now,
  locale,
  isAdmin,
  canManage,
  canRestore,
  serverName,
  jobs,
  exporting,
  onRetry,
  onPageChange,
  onReloadStatus,
  onDeleted,
  onExport,
}: BackupsTableCardProps) {
  const { t } = useTranslation("backups");

  if (loading && !hasData) return <Loading />;
  if (error && !hasData) return <ErrorState error={error} onRetry={onRetry} />;

  const refreshFailed = error ? (
    <div className="flex items-center gap-2">
      <RefreshError error={error} className="flex-1" />
      <Button size="sm" variant="outline" onClick={onRetry}>{t("common:try_again")}</Button>
    </div>
  ) : null;
  if (backups.length === 0) {
    return (
      <>
        {refreshFailed}
        <EmptyState title={t("empty_title")} hint={t("empty_hint")} />
      </>
    );
  }

  // The restorable backups, known only while every backup is on this page.
  const usable = total <= backups.length ? backups.filter((b) => !b.corrupt && !isExpired(b.expires_at, now)) : [];

  return (
    <>
      {refreshFailed}
      <Card className="overflow-hidden">
        <div className="overflow-x-auto">
          <table className="block w-full border-collapse text-xs md:table">
            <thead className="hidden md:table-header-group">
              <tr className="border-b border-border/60 bg-muted text-left text-[11px] text-muted-foreground">
                <th className="px-3.5 py-2 font-normal">{t("col_created")}</th>
                <th className="px-3.5 py-2 font-normal">{t("col_size")}</th>
                <th className="px-3.5 py-2 font-normal">{t("col_expires")}</th>
                {isAdmin && <th className="px-3.5 py-2 font-normal">{t("col_backup_owner")}</th>}
                {canManage && <th className="px-3.5 py-2 text-right font-normal">{t("col_actions")}</th>}
              </tr>
            </thead>
            <tbody className="block divide-y divide-border/50 md:table-row-group">
              {backups.map((b) => (
                <BackupRow
                  key={b.id}
                  b={b}
                  isLatest={b.id === latestID}
                  now={now}
                  locale={locale}
                  showOwner={isAdmin}
                  canManage={canManage}
                  canRestore={canRestore}
                  serverName={serverName}
                  jobs={jobs}
                  only={usable.length === 1 && usable[0].id === b.id}
                  exporting={exporting}
                  onReloadStatus={onReloadStatus}
                  onDeleted={onDeleted}
                  onExport={onExport}
                />
              ))}
            </tbody>
          </table>
        </div>
      </Card>

      {total > BACKUP_PAGE_SIZE && (
        <Pagination page={page} pageSize={BACKUP_PAGE_SIZE} total={total} onChange={onPageChange} />
      )}

      <Card className="border-dashed bg-transparent">
        <CardContent className="text-xs text-muted-foreground">{t("history_note")}</CardContent>
      </Card>
    </>
  );
}
