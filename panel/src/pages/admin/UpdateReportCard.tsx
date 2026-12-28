import { AlertTriangle, ArrowUpCircle, CheckCircle2, ExternalLink, Loader2, PackageCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { CopyField } from "@/components/CopyButton";
import { MessageLine } from "@/components/MessageLine";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useConfig, useRefreshSignal } from "@/lib/hooks";
import { formatAbsolute, formatRelative, shortCommit } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { UpdateComponent, UpdateComponentState } from "@/lib/types";
import { recordState } from "./hostRecord.utils";

const STATE_STYLE: Record<UpdateComponentState, string> = {
  available: "bg-amber-500/10 text-amber-600 dark:text-amber-400 border-amber-500/25",
  current: "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border-emerald-500/25",
  unknown: "bg-zinc-500/10 text-muted-foreground border-zinc-500/25",
  unreadable: "bg-rose-500/10 text-rose-500 border-rose-500/25",
  pinned: "bg-sky-500/10 text-sky-600 dark:text-sky-400 border-sky-500/25",
};

const COMPONENT_NAMES: Record<string, string> = { "felis-api": "Felis", velocity: "Velocity", jre: "Java", postgresql: "PostgreSQL" };

const FIX_COMMANDS = ["sudo felis update --record", "sudo journalctl -u felis-update-check -n 50 --no-pager"];
const clusterFixCommands = (namespace?: string) =>
  namespace
    ? [
        `sudo k3s kubectl -n ${namespace} create job felis-update-check-$(date +%s) --from=cronjob/felis-update-check`,
        `sudo k3s kubectl -n ${namespace} logs -l app.kubernetes.io/component=update-check --tail=50`,
      ]
    : [];

const INSTALL_COMMAND = "curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash";

const GRID = "sm:grid sm:grid-cols-[minmax(0,9rem)_minmax(0,1fr)_minmax(0,1fr)_7.5rem] sm:items-center sm:gap-3";

/** UpdateReportCard gives the commands of a cluster only once its namespace is known. */
export function UpdateReportCard({ cluster = false, namespace }: { cluster?: boolean; namespace?: string }) {
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const { data, error, reload } = useAsync(() => api.getUpdateReport(), []);
  useRefreshSignal(reload);
  const report = data?.report ?? null;
  const maxAgeHours = data ? Math.round(data.max_age_seconds / 3600) : 26;
  const available = report?.components.filter((c) => c.state === "available") ?? [];
  const incomplete = report?.components.some((c) => c.state === "unknown" || c.state === "unreadable") ?? false;
  const selectors = [...new Set(available.map((c) => c.selector).filter((s): s is string => !!s))];
  const devBuild = useConfig()?.build?.dev;
  const installCommand = devBuild ? `${INSTALL_COMMAND} -s -- --dev` : INSTALL_COMMAND;
  const applyCommand = cluster ? installCommand : ["sudo felis update", ...selectors.map((s) => `--${s}`)].join(" ");

  const fixCommands = cluster ? clusterFixCommands(namespace) : FIX_COMMANDS;

  const state = recordState(data, error, report !== null);

  const badge = (() => {
    if (state === "never" || state === "stale") {
      return (
        <Badge variant="destructive" className="gap-1">
          <AlertTriangle className="h-3 w-3" />
          {t(`versions_status_${state}`)}
        </Badge>
      );
    }
    if (state !== "ok") return null;
    if (available.length > 0) {
      return (
        <Badge className="gap-1 border-transparent bg-amber-500/15 text-amber-600 dark:text-amber-400">
          <ArrowUpCircle className="h-3 w-3" />
          {t("versions_status_available", { count: available.length })}
        </Badge>
      );
    }
    if (incomplete) return <Badge variant="muted">{t("versions_status_incomplete")}</Badge>;
    return (
      <Badge className="gap-1 border-transparent bg-emerald-500/15 text-emerald-500">
        <CheckCircle2 className="h-3 w-3" />
        {t("versions_status_current")}
      </Badge>
    );
  })();

  let reportIconTone = "text-primary";
  if (state === "stale" || state === "never") reportIconTone = "text-destructive";
  else if (available.length > 0) reportIconTone = "text-amber-500";

  return (
    <Card className="w-full">
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-3">
          <div className={cn("hidden sm:block", reportIconTone)}>
            <PackageCheck className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <CardTitle className="flex flex-wrap items-center gap-2">
              {t("versions_title")}
              {badge}
            </CardTitle>
            <p className="mt-0.5 text-xs text-muted-foreground">{t("versions_subtitle")}</p>
          </div>
        </div>
      </CardHeader>

      <CardContent className="space-y-4 text-sm">
        {state === "loading" && (
          <div className="flex items-center gap-2 text-xs text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("versions_loading")}
          </div>
        )}

        {state === "error" && <MessageLine kind="error" message={humanizeError(error)} />}

        {report && (
          <>
            <p className="text-xs text-muted-foreground">
              <span title={formatAbsolute(report.checked_at, locale)} className={cn(state === "stale" && "text-destructive")}>
                {t("versions_checked", { when: formatRelative(report.checked_at, Date.now(), locale), felis: report.felis })}
              </span>
            </p>
            {report.components.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t("versions_none")}</p>
            ) : (
              <div className="rounded-md border border-border">
                <div className={cn("hidden border-b px-3 py-2 text-[11px] font-semibold text-muted-foreground", GRID)}>
                  <div>{t("versions_col_component")}</div>
                  <div>{t("versions_col_installed")}</div>
                  <div>{t("versions_col_latest")}</div>
                  <div>{t("versions_col_status")}</div>
                </div>
                <ul className="divide-y divide-border">
                  {report.components.map((c) => (
                    <ComponentRow key={c.name} c={c} />
                  ))}
                </ul>
              </div>
            )}
          </>
        )}

        {state === "ok" && available.length > 0 && (
          <div className="space-y-2 rounded-lg border border-amber-500/25 bg-amber-500/5 p-4">
            <p className="text-xs leading-relaxed text-foreground">{t(cluster ? "versions_apply_hint_cluster" : "versions_apply_hint")}</p>
            <CopyField text={applyCommand} label={t("dbbackup_copy")} />
            {cluster && (
              <a
                href={`https://docs.felismc.com${locale.startsWith("zh") ? "" : "/en"}/operations/upgrade#update`}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex items-center gap-1 text-xs text-primary hover:underline"
              >
                {t("versions_upgrade_docs")}
                <ExternalLink className="h-3 w-3" aria-hidden="true" />
              </a>
            )}
          </div>
        )}

        {(state === "stale" || state === "never") && (
          <div className="space-y-3 rounded-lg border border-destructive/25 bg-destructive/5 p-4">
            <div className="flex items-start gap-2 text-destructive">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              <div className="space-y-1">
                <p className="font-semibold">
                  {state === "never" ? t("versions_never_title") : t("versions_stale_title", { hours: maxAgeHours })}
                </p>
                {fixCommands.length > 0 && (
                  <p className="text-xs leading-relaxed text-destructive/90">{t(cluster ? "versions_fix_hint_cluster" : "versions_fix_hint")}</p>
                )}
              </div>
            </div>
            {fixCommands.length > 0 && (
              <div className="space-y-2">
                {fixCommands.map((cmd) => (
                  <CopyField key={cmd} text={cmd} label={t("dbbackup_copy")} />
                ))}
              </div>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function ComponentRow({ c }: { c: UpdateComponent }) {
  const { t } = useTranslation("admin");
  return (
    <li className="px-3 py-2.5 text-xs">
      <div className={cn("flex flex-wrap items-center gap-x-3 gap-y-1", GRID)}>
        <div className="w-full font-semibold text-foreground sm:w-auto">{COMPONENT_NAMES[c.name] ?? c.name}</div>
        <div className="min-w-0 truncate font-mono text-muted-foreground" title={c.current}>
          <span className="sm:hidden">{t("versions_col_installed")}: </span>
          {c.current ?? "—"}
        </div>
        <div className="min-w-0 truncate font-mono" title={c.latest}>
          <span className="text-muted-foreground sm:hidden">{t("versions_col_latest")}: </span>
          {c.latest ? <span className="text-amber-600 dark:text-amber-400">{shortCommit(c.latest) ?? c.latest}</span> : <span className="text-muted-foreground">—</span>}
        </div>
        <div>
          <span className={cn("inline-block rounded border px-1.5 py-px text-[10px] font-semibold", STATE_STYLE[c.state])}>
            {t(`versions_state_${c.state}`)}
          </span>
        </div>
      </div>
      {c.error && <p className="mt-1 wrap-break-word text-[11px] leading-relaxed text-rose-500/90">{c.error}</p>}
      {c.note && <p className="mt-1 wrap-break-word text-[11px] leading-relaxed text-muted-foreground">{c.note}</p>}
    </li>
  );
}
