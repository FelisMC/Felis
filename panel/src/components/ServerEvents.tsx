import type { TFunction } from "i18next";
import { useId } from "react";
import { useTranslation } from "react-i18next";
import { History, PowerOff, RotateCcw } from "lucide-react";
import { DiagnosisAction, TechnicalDetails } from "@/components/TechnicalDetails";
import { DisclosureSummary } from "@/components/ui/disclosure-summary";
import { diskBlockedText } from "@/lib/diskRefusal";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { diagnoseRecovery } from "@/lib/serverDiagnosis";
import { cn } from "@/lib/utils";
import type { CrashInfo, ServerEvent, ServerStatus } from "@/lib/types";

function crashCause(t: TFunction,reason: string | undefined, exitCode: number): string {
  if (reason === "OOMKilled") return t("crash_cause_oom");
  if (reason === "Completed") return t("crash_cause_clean");
  if (reason === "Unresponsive") return t("crash_cause_unresponsive");
  if (reason === "ScratchFull") return t("crash_cause_scratch");
  if (reason === "HeapExhausted") return t("crash_cause_heap");
  return t("crash_cause_exit", { code: exitCode });
}

function eventText(t: TFunction,ev: ServerEvent): string {
  switch (ev.type) {
    case "Started":
      return t(ev.reason === "Woke" ? "event_woke" : "event_started");
    case "Restarted":
      return t("event_restarted");
    case "Evicted":
      return t(ev.reason === "NodeDisk" ? "event_evicted_disk" : "event_evicted_memory");
    case "Hibernated":
      return t("event_hibernated");
    case "Stopped":
      if (ev.reason === "Idle") return t("event_stopped_idle");
      if (ev.reason === "Exited") return t("event_stopped_exited");
      if (ev.reason === "WakeFailed") return t("event_stopped_wake_failed");
      if (ev.reason === "HibernationLost") return t("event_stopped_hibernation_lost");
      if (ev.reason === "Crashed" || ev.reason === "CrashLimit") return t("event_stopped_crash");
      if (ev.reason === "HostRestarted") return t("event_stopped_host");
      if (ev.reason === "DiskFull") return t("event_stopped_disk");
      return t("event_stopped");
    case "HostRestarted":
      return t(ev.stopping ? "event_host_stop" : "event_host_resume");
    case "StartFailed":
      return t("event_start_failed");
    case "DiskWarning":
      return t("event_disk_warning");
    case "DiskFull":
      return t(ev.reason === "Unmeasured" ? "event_disk_unmeasured" : "event_disk_full");
    case "Crashed": {
      const cause = crashCause(t, ev.reason, ev.exitCode ?? 0);
      if (!ev.stopping) {
        return ev.limit ? t("event_crashed_restart", { cause, n: ev.crashes, max: ev.limit }) : t("event_crashed_restart_any", { cause });
      }
      return t(ev.limit ? "event_crashed_stop_limit" : "event_crashed_stop_off", { cause, n: ev.crashes, max: ev.limit });
    }
  }
}

const PROBLEM: ReadonlySet<ServerEvent["type"]> = new Set(["Crashed", "Evicted", "HostRestarted", "StartFailed", "DiskWarning", "DiskFull"]);

function OutputBox({ text, labelId }: { text: string; labelId: string }) {
  return (
    // column-reverse keeps the newest lines in view when the output overflows
    <div role="region" aria-labelledby={labelId} tabIndex={0}
      className="flex max-h-36 flex-col-reverse overflow-auto rounded-md border border-border/70 bg-background/80">
      <pre className="whitespace-pre-wrap break-all px-2.5 py-2 font-mono text-[11px] leading-relaxed text-foreground/90">{text}</pre>
    </div>
  );
}

function CrashOutput({ text }: { text: string }) {
  const { t } = useTranslation("servers");
  const labelId = useId();
  return (
    <div className="space-y-1">
      <p id={labelId} className="text-[11px] font-medium text-foreground/80">{t("crash_last_output")}</p>
      <OutputBox text={text} labelId={labelId} />
    </div>
  );
}

function FoldedCrashOutput({ text }: { text: string }) {
  const { t } = useTranslation("servers");
  const labelId = useId();
  return (
    <details className="group mt-1 open:space-y-1">
      <DisclosureSummary id={labelId} size="sm">{t("crash_last_output")}</DisclosureSummary>
      <OutputBox text={text} labelId={labelId} />
    </details>
  );
}

/** RecoveryNotice explains a platform-made stop or recent crashes of a running server. */
export function RecoveryNotice({
  name,
  data,
  canManage = false,
}: {
  name?: string;
  data: ServerStatus;
  canManage?: boolean;
}) {
  const { t, i18n } = useTranslation("servers");
  const titleId = useId();
  const serverName = name ?? data.name;
  const stop = data.desiredState === "Stopped" ? data.autoStop : undefined;
  const crash = data.lastCrash;
  const when = (iso: string) => formatRelative(iso, Date.now(), i18n.language);
  const diagnosis = diagnoseRecovery(data);
  const output = crash?.message?.trimEnd();

  if (stop && stop.reason !== "Idle" && stop.reason !== "Exited") {
    const disk = stop.reason === "DiskFull";
    const crashed = !disk && stop.reason !== "HostRestarted";
    const at = crashed ? crash?.at ?? stop.at : stop.at;
    let titleKey = "autostop_host_title";
    let nextKey = "autostop_host_next";
    let body = t("autostop_host_body", { when: when(stop.at) });
    if (disk) {
      titleKey = "autostop_disk_title";
      nextKey = "autostop_disk_next";
      body = t("autostop_disk_body", { when: when(stop.at) });
    } else if (crashed) {
      const limitReached = stop.reason === "CrashLimit";
      titleKey = limitReached ? "autostop_crash_limit_title" : "autostop_crashed_title";
      nextKey = output ? "autostop_crash_next_output" : "autostop_crash_next";
      const cause = crash ? crashCause(t, crash.reason, crash.exitCode) : t("crash_cause_unknown");
      body = t(limitReached ? "autostop_crash_limit_body" : "autostop_crashed_body", {
        cause,
        when: when(crash?.at ?? stop.at),
        max: data.maxCrashRestarts,
      });
    }
    const title = t(titleKey);
    const next = disk && data.diskFull ? diskBlockedText(data.disk, t) : t(nextKey);
    return (
      <div role="status" aria-labelledby={titleId}
        className="flex shrink-0 items-start gap-2.5 rounded-lg border border-destructive/35 bg-destructive/10 px-3.5 py-2.5 text-xs">
        <PowerOff className="mt-0.5 h-4 w-4 shrink-0 text-destructive" />
        <div className="min-w-0 flex-1 space-y-1.5">
          <div className="space-y-0.5">
            <p id={titleId} className="font-medium text-foreground">{title}</p>
            <p className="text-muted-foreground" title={formatAbsolute(at, i18n.language)}>{body}</p>
          </div>
          {crashed && output && <CrashOutput text={output} />}
          <p className="text-[11px] text-muted-foreground">{next}</p>
          <DiagnosisAction serverName={serverName} actionKind={diagnosis?.actionKind} canManage={canManage} />
          <TechnicalDetails entries={diagnosis?.details ?? []} />
        </div>
      </div>
    );
  }
  if (data.phase === "Running" && data.recentCrashes && crash) {
    return (
      <div role="status" className="flex shrink-0 items-start gap-2.5 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3.5 py-2.5 text-xs">
        <RotateCcw className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
        <div className="min-w-0 flex-1 space-y-1.5">
          <p className="text-foreground/85" title={formatAbsolute(crash.at, i18n.language)}>
            {t(data.restartOnCrash ? "recent_crashes" : "recent_crashes_any", {
              n: data.recentCrashes,
              max: data.maxCrashRestarts,
              cause: crashCause(t, crash.reason, crash.exitCode),
              when: when(crash.at),
            })}
          </p>
          {output && <CrashOutput text={output} />}
          <DiagnosisAction serverName={serverName} actionKind={diagnosis?.actionKind} canManage={canManage} />
          <TechnicalDetails entries={diagnosis?.details ?? []} />
        </div>
      </div>
    );
  }
  return null;
}

/** ServerEventsCard lists what happened to the server; lastCrash adds the output of the newest crash. */
export function ServerEventsCard({ events, lastCrash }: { events: ServerEvent[]; lastCrash?: CrashInfo }) {
  const { t, i18n } = useTranslation("servers");
  const titleId = useId();
  const latest = [...events].reverse();
  const crashSeq = latest.find((ev) => ev.type === "Crashed")?.seq;
  const output = lastCrash?.message?.trimEnd();
  return (
    <section aria-labelledby={titleId} className="rounded-lg border border-border bg-card p-3.5">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <h2 id={titleId} className="flex items-center gap-2 text-xs font-medium">
          <History className="h-3.5 w-3.5 text-primary" />
          {t("events_title")}
        </h2>
        <p className="text-[11px] text-muted-foreground">{t("events_recent")}</p>
      </div>
      <ol className="space-y-2.5">
        {latest.map((ev) => (
          <li key={ev.seq} className="flex gap-2.5 text-xs">
            <span aria-hidden="true" className={cn("mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full", PROBLEM.has(ev.type) || ev.stopping ? "bg-red-500" : "bg-muted-foreground/50")} />
            <div className="min-w-0 flex-1">
              <span className="block leading-relaxed text-foreground">{eventText(t, ev)}</span>
              <time dateTime={ev.at} className="text-muted-foreground">
                {formatAbsolute(ev.at, i18n.language)} · {formatRelative(ev.at, Date.now(), i18n.language)}
              </time>
              {output && ev.seq === crashSeq && <FoldedCrashOutput text={output} />}
            </div>
          </li>
        ))}
      </ol>
    </section>
  );
}
