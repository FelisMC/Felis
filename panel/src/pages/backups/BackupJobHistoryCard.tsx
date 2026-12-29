import { Archive, Clock, Download, RotateCcw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { ErrorState } from "@/components/States";
import { formatAbsolute, formatRelative } from "@/lib/format";
import type { ServerJob } from "@/lib/types";
import { ChainNote, JobStateBadge } from "./BackupRow";
import { jobReason } from "./backups.utils";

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

function backupJobLabel(
  t: (key: string) => string,
  j: { kind: string; then_restore?: string | boolean; scheduled?: boolean; task?: boolean },
): string {
  if (j.kind === "backup") {
    if (j.then_restore) return t("job_pre_restore");
    if (j.task) return t("job_task");
    return t(j.scheduled ? "job_scheduled" : "job_backup");
  }
  const key = JOB_KIND_KEY[j.kind];
  return key ? t(key) : j.kind;
}

interface BackupJobHistoryCardProps {
  jobs: ServerJob[];
  error: unknown;
  now: number;
  locale: string;
  onRetry: () => void;
  onEndDownloads?: () => void;
}

function holdsVolume(j: ServerJob): boolean {
  return j.state === "running" && (j.kind === "export_files" || j.kind === "export_world");
}

export function BackupJobHistoryCard({
  jobs,
  error,
  now,
  locale,
  onRetry,
  onEndDownloads,
}: BackupJobHistoryCardProps) {
  const { t } = useTranslation("backups");
  if (error) return <ErrorState error={error} onRetry={onRetry} />;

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
              const reason = jobReason(t, j);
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
                    {onEndDownloads && holdsVolume(j) && (
                      <Button variant="ghost" size="sm" className="h-6 px-2 text-xs" onClick={onEndDownloads}>
                        {t("end_downloads")}
                      </Button>
                    )}
                    {j.state === "failed" && reason && (
                      <span className="max-w-88 wrap-break-word text-xs text-destructive" title={j.message || reason}>
                        {reason}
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
