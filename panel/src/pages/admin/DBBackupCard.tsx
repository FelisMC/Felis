import { AlertTriangle, CheckCircle2, Database, Loader2, Play } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyField } from "@/components/CopyButton";
import { useHostSupport } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useRefreshSignal } from "@/lib/hooks";
import { formatAbsolute, formatBytes, formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import { dbBackupLabel, recordState } from "./hostRecord.utils";

function Field({ label, children, title }: { label: string; children: React.ReactNode; title?: string }) {
  return (
    <div className="min-w-0 space-y-1">
      <dt className="text-[11px] font-medium text-muted-foreground">{label}</dt>
      <dd className="truncate text-sm font-semibold text-foreground" title={title}>
        {children}
      </dd>
    </div>
  );
}

const clusterFixCommands = (namespace: string) => [
  `sudo k3s kubectl -n ${namespace} create job felis-db-backup-$(date +%s) --from=cronjob/felis-db-backup`,
  `sudo k3s kubectl -n ${namespace} logs -l app.kubernetes.io/component=db-backup --tail=50`,
];

interface Props {
  /** onBackup starts a backup on the host. */
  onBackup?: () => void;
  backupBusy?: boolean;
  /** offsite says whether the off-site copy runs. */
  offsite?: boolean;
  /** cluster marks an in-cluster install, which backs up through a CronJob in namespace. */
  cluster?: boolean;
  /** namespace is unset until the host overview has been read; the cluster commands wait for it. */
  namespace?: string;
}

export function DBBackupCard({ onBackup, backupBusy = false, offsite, cluster = false, namespace }: Props) {
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const { data, error, reload } = useAsync(() => api.getDBBackup(), []);
  useRefreshSignal(reload);
  const supports = useHostSupport();
  const backupButton = onBackup && (
    <Button type="button" size="sm" disabled={backupBusy} onClick={onBackup}>
      {backupBusy ? <Loader2 className="animate-spin" /> : <Play />}
      {t("dbbackup_backup_now")}
    </Button>
  );
  const last = data?.last ?? null;
  const maxAgeHours = data ? Math.round(data.max_age_seconds / 3600) : 26;
  const serversError = last?.servers_error ?? "";
  // Stale refers to the daily timer's newest bundle, so when the newest record is another kind the alarm names the timer.
  const lastIsDaily = last?.label === "daily";

  const state = recordState(data, error, last !== null);
  const dailyAlarm = state === "stale" && !lastIsDaily;

  function resolveStaleTitle(): string {
    if (state === "never") return t("dbbackup_never_title");
    if (!dailyAlarm) return t("dbbackup_stale_title", { hours: maxAgeHours });
    if (last?.daily_at) {
      return t("dbbackup_daily_stale_title", {
        hours: maxAgeHours,
        when: formatRelative(last.daily_at, Date.now(), locale),
      });
    }
    return t("dbbackup_daily_never_title");
  }
  const staleTitle = resolveStaleTitle();
  let fixHintKey = dailyAlarm ? "dbbackup_daily_fix_hint" : "dbbackup_fix_hint";
  const dailyOff = cluster && !supports("db-backup");
  const clusterCommands = cluster && namespace && !onBackup && !dailyOff ? clusterFixCommands(namespace) : [];
  if (clusterCommands.length > 0) fixHintKey = "dbbackup_fix_hint_cluster";
  if (dailyOff) fixHintKey = "dbbackup_fix_hint_off";
  const firstPending = state === "never" && !data?.stale && !dailyOff;
  const overdue = state === "stale" || (state === "never" && !firstPending);

  const badge = (() => {
    switch (state) {
      case "ok":
        if (serversError) {
          return (
            <Badge className="gap-1 border-transparent bg-amber-500/15 text-amber-600 dark:text-amber-400">
              <AlertTriangle className="h-3 w-3" />
              {t("dbbackup_status_incomplete")}
            </Badge>
          );
        }
        return (
          <Badge className="gap-1 border-transparent bg-emerald-500/15 text-emerald-500">
            <CheckCircle2 className="h-3 w-3" />
            {t("dbbackup_status_ok")}
          </Badge>
        );
      case "stale":
      case "never":
        if (firstPending) return <Badge variant="muted">{t("dbbackup_status_never")}</Badge>;
        return (
          <Badge variant="destructive" className="gap-1">
            <AlertTriangle className="h-3 w-3" />
            {t(`dbbackup_status_${state}`)}
          </Badge>
        );
      default:
        return null;
    }
  })();

  let statusIconTone = "text-primary";
  if (overdue) statusIconTone = "text-destructive";
  else if (serversError) statusIconTone = "text-amber-600 dark:text-amber-400";

  return (
    <Card className="w-full">
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-3">
          <div className={cn("hidden sm:block", statusIconTone)}>
            <Database className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <CardTitle className="flex flex-wrap items-center gap-2">
              {t("dbbackup_title")}
              {badge}
            </CardTitle>
            <p className="mt-0.5 text-xs text-muted-foreground">{t("dbbackup_subtitle")}</p>
          </div>
        </div>
        {backupButton}
      </CardHeader>

      <CardContent className="space-y-4 text-sm">
        {state === "loading" && (
          <div className="flex items-center gap-2 text-xs text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("dbbackup_loading")}
          </div>
        )}

        {state === "error" && <MessageLine kind="error" message={humanizeError(error)} />}

        {last && (
          <dl className="grid grid-cols-2 gap-x-6 gap-y-4 lg:grid-cols-4">
            <Field label={t("dbbackup_field_when")} title={formatAbsolute(last.at, locale)}>
              <span className={cn(state === "stale" && lastIsDaily && "text-destructive")}>
                {formatRelative(last.at, Date.now(), locale) || "—"}
              </span>
              <span className="block truncate text-[11px] font-normal text-muted-foreground">
                {formatAbsolute(last.at, locale)}
              </span>
            </Field>
            <Field label={t("dbbackup_field_label")}>{dbBackupLabel(last.label, t)}</Field>
            <Field label={t("dbbackup_field_size")}>
              <span className="font-mono">{formatBytes(last.size_bytes)}</span>
            </Field>
            <Field label={t("dbbackup_field_schema")}>
              <span className="font-mono">{last.schema_version ? `#${last.schema_version}` : "—"}</span>
            </Field>
            <div className="col-span-2 min-w-0 space-y-1 lg:col-span-4">
              <dt className="text-[11px] font-medium text-muted-foreground">{t(cluster ? "dbbackup_field_file_cluster" : "dbbackup_field_file")}</dt>
              <dd className="break-all font-mono text-xs text-foreground">
                {last.dir.replace(/\/+$/, "")}/{last.name}
              </dd>
            </div>
          </dl>
        )}

        {firstPending && <p className="text-xs text-muted-foreground">{t("dbbackup_first_pending")}</p>}

        {overdue && (
          <div className="space-y-3 rounded-lg border border-destructive/25 bg-destructive/5 p-4">
            <div className="flex items-start gap-2 text-destructive">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              <div className="space-y-1">
                <p className="font-semibold">{staleTitle}</p>
                <p className="text-xs leading-relaxed text-destructive/90">
                  {t(fixHintKey)}
                </p>
              </div>
            </div>
            {clusterCommands.length > 0 && (
              <div className="space-y-2">
                {clusterCommands.map((cmd) => <CopyField key={cmd} text={cmd} label={t("dbbackup_copy")} />)}
              </div>
            )}
          </div>
        )}

        {serversError && (
          <div className="space-y-3 rounded-lg border border-amber-500/30 bg-amber-500/10 p-4">
            <div className="flex items-start gap-2 text-amber-800 dark:text-amber-200">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              <div className="min-w-0 space-y-1">
                <p className="font-semibold">{t("dbbackup_servers_title")}</p>
                <p className="text-xs leading-relaxed">{t("dbbackup_servers_hint")}</p>
                <p className="break-all font-mono text-[11px] opacity-80">{serversError}</p>
              </div>
            </div>
          </div>
        )}

        {data && !cluster && (
          <p className="rounded-md border border-border/40 bg-muted/15 p-3 text-[11px] leading-relaxed text-muted-foreground">
            {t(offsite ? "dbbackup_offsite_on" : "dbbackup_offsite_note")}
          </p>
        )}
      </CardContent>
    </Card>
  );
}
