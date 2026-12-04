import { Clock, Globe, Loader2, Megaphone, Pencil, Play, Terminal, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Schedule } from "@/lib/types";
import { commandsOf, detailText, progress, RESULT_STYLE, STEP_ICONS, stepsText, summary, titleOf } from "./schedule.utils";
import { Why } from "./ScheduleDialog";

export function ScheduleRow({
  s,
  now,
  locale,
  browser,
  toggling,
  onToggle,
  onRun,
  onEdit,
  onDelete,
}: {
  s: Schedule;
  now: number;
  locale: string;
  browser: string;
  toggling: boolean;
  onToggle: () => void;
  onRun: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation("schedules");
  const lead = s.steps.find((step) => step.type !== "delay") ?? s.steps[0];
  const Icon = lead ? STEP_ICONS[lead.type] : Terminal;
  const title = titleOf(s, t);
  const commands = commandsOf(s.steps);
  const busy = s.run_state !== "";
  const why = busy ? t("busy_hint") : undefined;
  const result = s.last_result ? RESULT_STYLE[s.last_result] : null;
  const detail = detailText(s, t);

  return (
    <li className="flex flex-col gap-3 p-4 sm:flex-row sm:items-start sm:justify-between">
      <div className="flex min-w-0 flex-1 gap-3">
        <div
          className={cn(
            "mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-md",
            s.enabled ? "bg-primary/10 text-primary" : "bg-muted text-muted-foreground",
          )}
        >
          <Icon className="h-4 w-4" />
        </div>
        <div className="min-w-0 flex-1 space-y-1.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <p className={cn("min-w-0 truncate text-sm font-medium", !s.enabled && "text-muted-foreground")} title={title}>
              {title}
            </p>
            {!s.enabled && <Badge variant="muted">{t("off_badge")}</Badge>}
            {s.warn_minutes > 0 && (
              <Badge variant="outline" className="gap-1 font-normal text-muted-foreground">
                <Megaphone className="h-3 w-3" />
                {t("warn_badge", { count: s.warn_minutes })}
              </Badge>
            )}
            {busy && (
              <Badge className="gap-1">
                <Loader2 className="h-3 w-3 animate-spin" />
                {progress(s, t)}
              </Badge>
            )}
          </div>
          {s.label && <p className="text-xs text-muted-foreground">{stepsText(s.steps, t)}</p>}
          <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground">
            <span className="inline-flex items-center gap-1.5">
              <Clock className="h-3.5 w-3.5 shrink-0" />
              {summary(s, t)}
            </span>
            {s.timezone !== browser && (
              <span className="inline-flex items-center gap-1 text-xs" title={t("tz_differs", { zone: s.timezone, browser })}>
                <Globe className="h-3 w-3 shrink-0" />
                {s.timezone}
              </span>
            )}
            {s.max_runs > 0 && (
              <span className="text-xs">{t("runs_progress", { count: s.run_count, max: s.max_runs })}</span>
            )}
          </p>
          {commands.map((command, i) => (
            <code key={i} className="block w-fit max-w-full truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs" title={command}>
              {command}
            </code>
          ))}
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
            {s.next_run_at ? (
              <span title={formatAbsolute(s.next_run_at, locale)}>
                {t("next_run", { when: formatRelative(s.next_run_at, now, locale) })}
              </span>
            ) : (
              <span>{t("next_run_off")}</span>
            )}
            {(() => {
              if (result && s.last_run_at) {
                return (
                  <span className="inline-flex items-center gap-1.5">
                    <span className={cn("inline-flex items-center gap-1 font-medium", result.className)}>
                      <result.icon className="h-3.5 w-3.5" />
                      {t(`result_${s.last_result}`)}
                    </span>
                    <span title={formatAbsolute(s.last_run_at, locale)}>
                      {t("last_run", { when: formatRelative(s.last_run_at, now, locale) })}
                    </span>
                  </span>
                );
              }
              if (s.last_run_at) {
                // A claim sets last_run_at to its start and clears the result, so
                // this is the run in progress.
                return (
                  <span title={formatAbsolute(s.last_run_at, locale)}>
                    {t("run_started_at", { when: formatRelative(s.last_run_at, now, locale) })}
                  </span>
                );
              }
              return <span>{t("never_run")}</span>;
            })()}
          </div>
          {detail && (
            <p
              className={cn(
                "line-clamp-2 break-words text-xs",
                s.last_result === "failed" ? "text-destructive" : "text-muted-foreground",
              )}
              title={s.last_detail}
            >
              {detail}
            </p>
          )}
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2 pl-12 sm:flex-col sm:items-end sm:pl-0">
        <Why why={why}>
          <button
            type="button"
            role="switch"
            aria-checked={s.enabled}
            aria-label={t("toggle_label", { name: title })}
            disabled={busy || toggling}
            onClick={onToggle}
            className={cn(
              "relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full transition-colors",
              "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
              "disabled:cursor-not-allowed disabled:opacity-50",
              s.enabled ? "bg-primary" : "bg-input",
            )}
          >
            <span
              className={cn(
                "inline-block h-4 w-4 rounded-full bg-background shadow transition-transform",
                s.enabled ? "translate-x-[18px]" : "translate-x-0.5",
              )}
            />
          </button>
        </Why>
        <div className="flex flex-wrap gap-1.5">
          <Why why={why}>
            <Button size="sm" variant="outline" onClick={onRun} disabled={busy}>
              <Play className="h-3.5 w-3.5" />
              {t("run_now")}
            </Button>
          </Why>
          <Why why={why}>
            <Button size="sm" variant="outline" onClick={onEdit} disabled={busy}>
              <Pencil className="h-3.5 w-3.5" />
              {t("edit")}
            </Button>
          </Why>
          <Why why={why}>
            <Button
              size="sm"
              variant="outline"
              className="text-destructive hover:border-destructive/40 hover:bg-destructive/10 hover:text-destructive"
              onClick={onDelete}
              disabled={busy}
            >
              <Trash2 className="h-3.5 w-3.5" />
              {t("delete")}
            </Button>
          </Why>
        </div>
      </div>
    </li>
  );
}

