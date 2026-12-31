import { useId } from "react";
import { Link } from "react-router";
import { HelpCircle, Loader2, Moon, ShieldAlert, Snowflake, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MAX_AUTO_RESTARTS, type StartFailure } from "@/components/phase.utils";
import { startTimeoutText } from "@/components/server-config/config.utils";
import { DiagnosisAction, TechnicalDetails } from "@/components/TechnicalDetails";
import { serverNow } from "@/lib/clock";
import { formatBytes, formatDuration } from "@/lib/format";
import { cpuLimitMilli, cpuUsage, limitsInForce, measuredDisk, memoryLimit, memoryUsage } from "@/lib/resourceUsage";
import {
  crashDetails, diagnoseHibernation, diagnoseStartup, outOfMemory, startupHeld, startupOverran, type HibernationDiagnosis, type RunContent,
} from "@/lib/serverDiagnosis";
import type { Phase, ServerHibernation, ServerStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

const STRIP_CLASS = "shrink-0 space-y-2 border-b border-zinc-800 bg-zinc-900/70 px-4 py-3 text-sm text-zinc-300";
const STRIP_BLOCKED_CLASS = "border-l-2 border-l-amber-500";

type HibernationKind = "freezing" | "frozen" | "waking" | HibernationDiagnosis["kind"];

const HIBERNATION_ICONS: Record<HibernationKind, { Icon: LucideIcon; className: string }> = {
  freezing: { Icon: Loader2, className: "animate-spin text-primary" },
  frozen: { Icon: Snowflake, className: "text-indigo-300" },
  wake_blocked: { Icon: ShieldAlert, className: "text-amber-400" },
  wake_blocked_cpu: { Icon: ShieldAlert, className: "text-amber-400" },
  waking: { Icon: Loader2, className: "animate-spin text-primary" },
};

const STARTUP_HINTS: Partial<Record<NonNullable<ServerStatus["startup"]>["stage"], string>> = {
  installing: "startup_installing_hint",
  failed: "startup_failed_hint",
};

function failedStartBody(retrying: boolean, overran: boolean): string {
  if (overran) return retrying ? "server_overran_retrying_body" : "server_overran_body";
  return retrying ? "server_failed_retrying_body" : "server_failed_body";
}

/** percent is how full a bar is drawn; an unknown use or limit leaves it empty. */
function percent(used: number | undefined, limit: number | null | undefined): number {
  return used !== undefined && limit ? Math.min(100, Math.round((used / limit) * 100)) : 0;
}

export function LiveTelemetryStrip({ name, data, interactive }: { name: string; data: ServerStatus; interactive: boolean }) {
  const { t } = useTranslation("servers");
  const limits = limitsInForce(data);
  const disk = measuredDisk(data.disk);
  const cpuText = cpuUsage(t, data.cpuMilli, limits.cpu);
  const memText = memoryUsage(data.memoryBytes, limits.memory);
  const diskText = disk ? `${formatBytes(disk.usedBytes)} / ${formatBytes(disk.limitBytes)}` : "—";
  const playersKnown = data.phase === "Running" && !data.playerCountUnknown;
  const playersText = playersKnown ? `${data.playersOnline} / ${data.playersMax}` : "—";

  const cpuPct = percent(data.cpuMilli, cpuLimitMilli(limits.cpu));
  const memPct = percent(data.memoryBytes, memoryLimit(limits.memory));
  const diskPct = percent(disk?.usedBytes, disk?.limitBytes);
  const playerPct = playersKnown ? percent(data.playersOnline, data.playersMax) : 0;

  const cells = [
    { key: "cpu", label: t("usage_cpu"), value: cpuText, pct: cpuPct, accent: true, to: `/servers/${name}/monitor` },
    { key: "mem", label: t("usage_memory"), value: memText, pct: memPct, accent: false, to: `/servers/${name}/monitor` },
    { key: "disk", label: t("disk_title"), value: diskText, pct: diskPct, accent: false, to: `/servers/${name}/monitor` },
    { key: "players", label: t("tab_players"), value: playersText, pct: playerPct, accent: true, to: `/servers/${name}/players` },
  ].filter(({ key }) => key !== "players" || !data.program);

  return (
    <div
      role="region"
      aria-label={t("telemetry_label")}
      className={cn(
        "grid shrink-0 grid-cols-2 overflow-hidden rounded-lg border border-border bg-card",
        "shadow-[0_1px_2px_rgba(0,0,0,0.03)] dark:shadow-none",
        cells.length === 3 ? "sm:grid-cols-3" : "sm:grid-cols-4",
      )}
    >
      {cells.map(({ key, label, value, pct, accent, to }, i) => {
        // Two columns on phones and a single row from sm, so each cell draws only its inner edges.
        const edges = cn(
          "border-border/60",
          i >= 2 && "border-t sm:border-t-0",
          i % 2 === 1 && "border-l",
          i === 2 && "sm:border-l",
          i === 2 && cells.length === 3 && "col-span-2 sm:col-span-1",
        );
        const inner = (
          <>
            <div className="mb-1.5 flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
              <span className="truncate">{label}</span>
              <span className="shrink-0 font-mono font-medium text-foreground tabular-nums">{value}</span>
            </div>
            <div className="h-[2px] w-full overflow-hidden rounded-full bg-secondary">
              <div
                className={cn("h-full rounded-full transition-all", accent ? "bg-primary" : "bg-foreground/35")}
                style={{ width: `${pct}%` }}
              />
            </div>
          </>
        );
        return interactive ? (
          <Link
            key={key}
            to={to}
            className={cn(
              "block px-3.5 py-2.5 transition-colors hover:bg-accent/45",
              "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
              edges,
            )}
          >
            {inner}
          </Link>
        ) : (
          <div key={key} className={cn("px-3.5 py-2.5", edges)}>
            {inner}
          </div>
        );
      })}
    </div>
  );
}

function useNotStreamingCopy(phase: Phase): { icon: LucideIcon; title: string; body: string; spin?: boolean } {
  const { t } = useTranslation("servers");
  switch (phase) {
    case "Starting":
      return {
        icon: Loader2,
        title: t("server_waking_title"),
        body: t("server_waking_body"),
        spin: true,
      };
    case "Stopped":
      return {
        icon: Moon,
        title: t("server_asleep_title"),
        body: t("server_asleep_body"),
      };
    default:
      return {
        icon: HelpCircle,
        title: t("console_offline_title"),
        body: t("console_offline_body"),
      };
  }
}

export function NotStreaming({ phase }: { phase: Phase }) {
  const { icon: Icon, title, body, spin } = useNotStreamingCopy(phase);
  return (
    <div className="flex max-w-md flex-col items-center gap-2 text-sm text-zinc-500">
      <Icon className={cn("h-5 w-5 text-zinc-600", spin && "animate-spin")} />
      <p className="font-medium text-zinc-300">{title}</p>
      <p>{body}</p>
    </div>
  );
}

export function StoppingStrip({ name, countingDown, canManage }: { name: string; countingDown: boolean; canManage: boolean }) {
  const { t } = useTranslation("servers");
  return (
    <div role="status" className={STRIP_CLASS}>
      <p className="flex items-center gap-2 font-medium text-zinc-100">
        <Loader2 className="h-4 w-4 animate-spin text-primary" />
        {t(countingDown ? "server_stop_countdown_title" : "server_shutting_down_title")}
      </p>
      <p>{t(countingDown ? "server_stop_countdown_body" : "server_shutting_down_body")}</p>
      {canManage && !countingDown && (
        <Link
          to={`/servers/${name}/settings`}
          className="block text-xs text-zinc-400 underline decoration-zinc-600 underline-offset-2 hover:text-zinc-200"
        >
          {t("server_shutting_down_force")}
        </Link>
      )}
    </div>
  );
}

export function StartupStrip({
  name,
  startup,
  content,
  blocked,
  canManage,
  isOwner,
  showHostRecovery,
  onRetry,
}: {
  name: string;
  startup: NonNullable<ServerStatus["startup"]>;
  content: RunContent;
  blocked: boolean;
  canManage: boolean;
  isOwner: boolean;
  showHostRecovery: boolean;
  onRetry: () => void;
}) {
  const { t } = useTranslation("servers");
  const waited = startup.startedAt ? Math.max(0, Math.floor((serverNow() - new Date(startup.startedAt).getTime()) / 1000)) : null;
  const diagnosis = diagnoseStartup(startup, content);
  const held = startupHeld(startup);
  // The message of a held start can contain a host's address.
  const rawLine = held && !isOwner ? undefined : diagnosis?.rawLine;
  const hintKey = diagnosis?.suggestionKey ?? STARTUP_HINTS[startup.stage] ?? "startup_hint";
  return (
    <div role="status" className={cn(STRIP_CLASS, blocked && STRIP_BLOCKED_CLASS)}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="flex flex-wrap items-center gap-x-2 gap-y-0.5 font-medium text-zinc-100">
          {blocked ? <ShieldAlert className="h-4 w-4 text-amber-400" /> : <Loader2 className="h-4 w-4 animate-spin text-primary" />}
          {t(held ? "startup_held" : `startup_${startup.stage}`)}
          {waited !== null && <span className="text-xs font-normal text-zinc-500">{t("startup_elapsed", { duration: formatDuration(waited, t) })}</span>}
        </p>
        <DiagnosisAction
          serverName={name}
          actionKind={diagnosis?.actionKind}
          canManage={canManage}
          onRetry={onRetry}
          tone="console"
        />
      </div>
      {diagnosis && <p className="wrap-break-word">{t(diagnosis.summaryKey, { ...diagnosis.params })}</p>}
      <p className={cn("text-xs", diagnosis?.suggestionKey ? "text-zinc-400" : "text-zinc-500")}>{t(hintKey)}</p>
      {diagnosis && (
        <TechnicalDetails
          tone="console"
          rawLine={rawLine}
          entries={diagnosis.details}
          hostRecoveryServer={isOwner && showHostRecovery ? name : undefined}
        />
      )}
    </div>
  );
}

export function HibernationStrip({ hibernation, waking }: { hibernation: ServerHibernation; waking: boolean }) {
  const { t } = useTranslation("servers");
  const diagnosis = diagnoseHibernation(hibernation);
  const frozen = hibernation.stage === "Frozen" && !waking;
  let kind: HibernationKind = diagnosis?.kind ?? "waking";
  if (hibernation.stage === "Freezing") kind = "freezing";
  else if (frozen) kind = "frozen";

  const { Icon, className: iconClass } = HIBERNATION_ICONS[diagnosis?.kind ?? kind];
  return (
    <div role="status" className={cn(STRIP_CLASS, diagnosis && STRIP_BLOCKED_CLASS)}>
      <p className="flex items-center gap-2 font-medium text-zinc-100">
        <Icon className={cn("h-4 w-4", iconClass)} />
        {t(`hibernation_${kind}_title`)}
      </p>
      <p>{t(`hibernation_${kind}_body`, { size: formatBytes(hibernation.swappedBytes ?? 0) })}</p>
      {diagnosis && <TechnicalDetails tone="console" rawLine={diagnosis.rawLine} entries={diagnosis.details} />}
    </div>
  );
}

export function FailedStartNotice({
  name,
  data,
  failure,
  autoRestarts,
  canManage,
  isOwner,
}: {
  name: string;
  data: ServerStatus;
  failure: StartFailure;
  autoRestarts: number;
  canManage: boolean;
  isOwner: boolean;
}) {
  const { t } = useTranslation("servers");
  const retrying = failure === "retrying";
  const titleId = useId();
  const details = data.lastCrash ? crashDetails(data.lastCrash) : [];
  const startupDiag = data.startup ? diagnoseStartup(data.startup, data) : null;
  const overran = data.startup !== undefined && startupOverran(data.startup);
  const actionKind = startupDiag?.actionKind ?? (overran || outOfMemory(data.lastCrash) ? "settings" : undefined);

  return (
    <div
      role="status"
      aria-labelledby={titleId}
      className="flex items-start gap-3 border-b border-zinc-800 bg-red-950/40 px-4 py-3 text-sm text-zinc-300"
    >
      <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0 text-red-400" />
      <div className="min-w-0 flex-1 space-y-2">
        <div className="space-y-0.5">
          <p id={titleId} className="font-medium text-zinc-100">
            {retrying ? t("server_failed_retrying_title") : t("server_failed_title")}
          </p>
          <p>
            {t(failedStartBody(retrying, overran), {
              used: autoRestarts,
              max: MAX_AUTO_RESTARTS,
              minutes: startTimeoutText(data.startTimeoutSeconds),
            })}
          </p>
          {overran && <p>{t("server_overran_hint")}</p>}
        </div>
        <DiagnosisAction serverName={name} actionKind={actionKind} canManage={canManage} tone="console" />
        <TechnicalDetails
          tone="console"
          entries={details}
          hostRecoveryServer={isOwner && failure === "gaveUp" ? name : undefined}
        />
      </div>
    </div>
  );
}
