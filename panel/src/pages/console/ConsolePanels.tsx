import { useId } from "react";
import { Link } from "react-router-dom";
import { HelpCircle, Loader2, Moon, ShieldAlert, Snowflake, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MAX_AUTO_RESTARTS, type StartFailure } from "@/components/phase.utils";
import { DiagnosisAction, TechnicalDetails } from "@/components/TechnicalDetails";
import { formatBytes, formatDuration } from "@/lib/format";
import { cpuUsage, memoryUsage } from "@/lib/resourceUsage";
import { diagnoseHibernation, diagnoseStartup, type TechnicalDetailEntry } from "@/lib/serverDiagnosis";
import type { Phase, ServerHibernation, ServerStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

const STRIP_CLASS = "shrink-0 space-y-2 border-b border-zinc-800 bg-zinc-900/70 px-4 py-3 text-sm text-zinc-300";
const STRIP_BLOCKED_CLASS = "border-l-2 border-l-amber-500";

type HibernationKind = "freezing" | "frozen" | "wake_blocked" | "waking";

const HIBERNATION_ICONS: Record<HibernationKind, { Icon: LucideIcon; className: string }> = {
  freezing: { Icon: Loader2, className: "animate-spin text-primary" },
  frozen: { Icon: Snowflake, className: "text-indigo-300" },
  wake_blocked: { Icon: ShieldAlert, className: "text-amber-400" },
  waking: { Icon: Loader2, className: "animate-spin text-primary" },
};

function startupHint(suggestionKey: string | undefined, failed: boolean) {
  if (suggestionKey) return { key: suggestionKey, className: "text-zinc-400" };
  return { key: failed ? "startup_failed_hint" : "startup_hint", className: "text-zinc-500" };
}

function parseCpuMilli(limit?: string): number | null {
  if (!limit) return null;
  const s = limit.trim();
  if (s.endsWith("m")) {
    const n = Number(s.slice(0, -1));
    return Number.isFinite(n) && n > 0 ? n : null;
  }
  const n = Number(s);
  return Number.isFinite(n) && n > 0 ? n * 1000 : null;
}

const MEM_UNIT_MULT: Record<string, number> = {
  gi: 1024 ** 3,
  g: 1024 ** 3,
  mi: 1024 ** 2,
  m: 1024 ** 2,
  ki: 1024,
  k: 1024,
};

function parseMemBytes(limit?: string): number | null {
  if (!limit) return null;
  const m = /^(\d+(?:\.\d+)?)\s*(Gi|Mi|Ki|G|M|K)?i?B?$/i.exec(limit.trim());
  if (!m) return null;
  const val = Number(m[1]);
  const unit = (m[2] ?? "").toLowerCase();
  const mult = MEM_UNIT_MULT[unit] ?? 1;
  return Number.isFinite(val) && val > 0 ? val * mult : null;
}

export function LiveTelemetryStrip({ name, data, interactive }: { name: string; data: ServerStatus; interactive: boolean }) {
  const { t } = useTranslation("servers");
  const cpuText = cpuUsage(t, data.cpuMilli, data.cpu);
  const memText = memoryUsage(data.memoryBytes, data.memory);
  const diskText = data.disk ? `${formatBytes(data.disk.usedBytes)} / ${formatBytes(data.disk.limitBytes)}` : "—";
  const playersText =
    data.phase === "Running" && !data.playerCountUnknown ? `${data.playersOnline} / ${data.playersMax}` : "—";

  const cpuLimit = parseCpuMilli(data.cpu);
  const cpuPct = data.cpuMilli != null && cpuLimit ? Math.min(100, Math.round((data.cpuMilli / cpuLimit) * 100)) : 0;
  const memLimit = parseMemBytes(data.memory);
  const memPct = data.memoryBytes != null && memLimit ? Math.min(100, Math.round((data.memoryBytes / memLimit) * 100)) : 0;
  const diskPct = data.disk && data.disk.limitBytes > 0 ? Math.min(100, Math.round((data.disk.usedBytes / data.disk.limitBytes) * 100)) : 0;
  const playerPct = data.phase === "Running" && data.playersMax > 0 ? Math.min(100, Math.round((data.playersOnline / data.playersMax) * 100)) : 0;

  const cells = [
    { key: "cpu", label: t("usage_cpu"), value: cpuText, pct: cpuPct, accent: true, to: `/servers/${name}/monitor` },
    { key: "mem", label: t("usage_memory"), value: memText, pct: memPct, accent: false, to: `/servers/${name}/monitor` },
    { key: "disk", label: t("disk_title"), value: diskText, pct: diskPct, accent: false, to: `/servers/${name}/monitor` },
    { key: "players", label: t("tab_players"), value: playersText, pct: playerPct, accent: true, to: `/servers/${name}/players` },
  ];

  return (
    <div
      role="region"
      aria-label={t("telemetry_label")}
      className={cn(
        "grid shrink-0 grid-cols-2 overflow-hidden rounded-lg border border-border bg-card",
        "shadow-[0_1px_2px_rgba(0,0,0,0.03)] sm:grid-cols-4 dark:shadow-none",
      )}
    >
      {cells.map(({ key, label, value, pct, accent, to }, i) => {
        // Two columns on phones and one row of four from sm, so each cell draws only its inner edges.
        const edges = cn("border-border/60", i >= 2 && "border-t sm:border-t-0", i % 2 === 1 && "border-l", i === 2 && "sm:border-l");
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
              "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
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

function useNotStreamingCopy(phase: Phase, waitingForContainer: boolean): { icon: LucideIcon; title: string; body: string; spin?: boolean } {
  const { t } = useTranslation("servers");
  if (waitingForContainer) return { icon: HelpCircle, title: t("logs_unavailable_title"), body: t("logs_unavailable_body") };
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
    case "Stopping":
      return {
        icon: Moon,
        title: t("server_shutting_down_title"),
        body: t("server_shutting_down_body"),
      };
    default:
      return {
        icon: HelpCircle,
        title: t("console_offline_title"),
        body: t("console_offline_body"),
      };
  }
}

export function NotStreaming({ phase, waitingForContainer = false }: { phase: Phase; waitingForContainer?: boolean }) {
  const { icon: Icon, title, body, spin } = useNotStreamingCopy(phase, waitingForContainer);
  return (
    <div className="flex max-w-md flex-col items-center gap-2 text-sm text-zinc-500">
      <Icon className={cn("h-5 w-5 text-zinc-600", spin && "animate-spin")} />
      <p className="font-medium text-zinc-300">{title}</p>
      <p>{body}</p>
    </div>
  );
}

export function StartupStrip({
  name,
  startup,
  blocked,
  canManage,
  isOwner,
  showHostRecovery,
  onRetry,
}: {
  name: string;
  startup: NonNullable<ServerStatus["startup"]>;
  blocked: boolean;
  canManage: boolean;
  isOwner: boolean;
  showHostRecovery: boolean;
  onRetry: () => void;
}) {
  const { t } = useTranslation("servers");
  const waited = startup.startedAt ? Math.max(0, Math.floor((Date.now() - new Date(startup.startedAt).getTime()) / 1000)) : null;
  const diagnosis = diagnoseStartup(startup);
  const hint = startupHint(diagnosis?.suggestionKey, startup.stage === "failed");
  return (
    <div role="status" className={cn(STRIP_CLASS, blocked && STRIP_BLOCKED_CLASS)}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="flex flex-wrap items-center gap-x-2 gap-y-0.5 font-medium text-zinc-100">
          {blocked ? <ShieldAlert className="h-4 w-4 text-amber-400" /> : <Loader2 className="h-4 w-4 animate-spin text-primary" />}
          {t(`startup_${startup.stage}`)}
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
      {diagnosis && <p className="break-words">{t(diagnosis.summaryKey, diagnosis.params)}</p>}
      <p className={cn("text-xs", hint.className)}>{t(hint.key)}</p>
      {diagnosis && (
        <TechnicalDetails
          tone="console"
          rawLine={diagnosis.rawLine}
          entries={diagnosis.details}
          hostRecoveryServer={isOwner && showHostRecovery ? name : undefined}
        />
      )}
    </div>
  );
}

export function HibernationStrip({
  name,
  hibernation,
  waking,
  canManage,
}: {
  name: string;
  hibernation: ServerHibernation;
  waking: boolean;
  canManage: boolean;
}) {
  const { t } = useTranslation("servers");
  const diagnosis = diagnoseHibernation(hibernation);
  const blocked = !!diagnosis;
  const frozen = hibernation.stage === "Frozen" && !waking;
  let kind: HibernationKind = "waking";
  if (hibernation.stage === "Freezing") kind = "freezing";
  else if (frozen) kind = "frozen";
  else if (blocked) kind = "wake_blocked";

  const { Icon, className: iconClass } = HIBERNATION_ICONS[blocked ? "wake_blocked" : kind];
  return (
    <div role="status" className={cn(STRIP_CLASS, blocked && STRIP_BLOCKED_CLASS)}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="flex items-center gap-2 font-medium text-zinc-100">
          <Icon className={cn("h-4 w-4", iconClass)} />
          {t(`hibernation_${kind}_title`)}
        </p>
        <DiagnosisAction serverName={name} actionKind={diagnosis?.actionKind} canManage={canManage} tone="console" />
      </div>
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
  const details: TechnicalDetailEntry[] = [];
  if (data.lastCrash) {
    details.push({ labelKey: "diag_detail_reason", value: data.lastCrash.reason || "Error" });
    details.push({ labelKey: "diag_detail_exit_code", value: String(data.lastCrash.exitCode) });
    details.push({ labelKey: "diag_detail_at", value: data.lastCrash.at });
  }
  const startupDiag = data.startup ? diagnoseStartup(data.startup) : null;
  const actionKind = startupDiag?.actionKind ?? (data.lastCrash?.reason === "OOMKilled" || data.lastCrash?.exitCode === 137 ? "settings" : undefined);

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
            {retrying
              ? t("server_failed_retrying_body", { used: autoRestarts, max: MAX_AUTO_RESTARTS })
              : t("server_failed_body")}
          </p>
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
