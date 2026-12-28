import { useTranslation } from "react-i18next";
import { AreaChart } from "@/components/AreaChart";
import { MetricTile } from "@/components/MetricTile";
import { RefreshError } from "@/components/States";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { api } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { useAsync, usePolling } from "@/lib/hooks";
import { formatAbsolute, formatBytes } from "@/lib/format";
import { cpuUsage, measuredDisk, memoryLimit, memoryUsage } from "@/lib/resourceUsage";
import type { ServerDiskUsage } from "@/lib/types";
import { cn } from "@/lib/utils";

function resolveDiskTone(diskFull: boolean, fraction: number): "danger" | "warn" | undefined {
  if (diskFull) return "danger";
  if (fraction >= 0.9) return "warn";
  return undefined;
}

function resolveDiskBarClass(diskFull: boolean, fraction: number): string {
  if (diskFull) return "bg-destructive";
  if (fraction >= 0.9) return "bg-amber-500";
  return "bg-primary";
}

/** UsageState is what the page knows about the server's process; unknown means its status could not be read. */
export type UsageState = "running" | "starting" | "hibernated" | "stopped" | "unknown";

function resolveUsageFootnoteKey(state: UsageState, hasCurrent: boolean, hasCurve: boolean): string {
  if (state === "stopped") return hasCurve ? "usage_stopped" : "usage_stopped_empty";
  if (state === "hibernated") return "usage_hibernated";
  if (hasCurrent) return "usage_cpu_basis";
  return state === "starting" ? "usage_starting" : "usage_unavailable";
}

function DiskSampleNote({ disk }: { disk: ServerDiskUsage }) {
  const { t, i18n } = useTranslation("servers");
  if (disk.coverage === "partial") return <>{t("disk_partial")}</>;
  return (
    <>
      {t(disk.stale ? "disk_stale" : "disk_sampled")}{" "}
      <time dateTime={disk.sampledAt}>{formatAbsolute(disk.sampledAt, i18n.language)}</time>
    </>
  );
}

export function DiskUsage({ disk, diskFull = false }: { disk?: ServerDiskUsage; diskFull?: boolean }) {
  const { t } = useTranslation("servers");
  const measured = measuredDisk(disk);
  const fraction = measured ? measured.usedBytes / measured.limitBytes : 0;
  const value = measured
    ? t("disk_value", { used: formatBytes(measured.usedBytes), limit: formatBytes(measured.limitBytes) })
    : "—";
  const tone = resolveDiskTone(diskFull, fraction);
  const barClass = resolveDiskBarClass(diskFull, fraction);

  return (
    <section aria-label={t("disk_title")} className="grid min-w-0">
      <MetricTile label={t("disk_title")} value={value} muted={!measured} tone={tone}>
        <div className="space-y-2">
          {measured ? (
            <>
              <div
                role="meter"
                aria-label={t("disk_title")}
                aria-valuemin={0}
                aria-valuemax={measured.limitBytes}
                aria-valuenow={Math.min(measured.usedBytes, measured.limitBytes)}
                aria-valuetext={value}
                className="h-1.5 overflow-hidden rounded-full bg-secondary"
              >
                <div
                  className={cn(
                    "h-full origin-left animate-bar-grow rounded-full transition-[width,background-color] duration-500 ease-[cubic-bezier(0.22,1,0.36,1)]",
                    barClass,
                  )}
                  style={{ width: `${Math.min(100, fraction * 100)}%` }}
                />
              </div>
              <p className="text-[11px] text-muted-foreground">
                <DiskSampleNote disk={measured} />
              </p>
            </>
          ) : (
            <p className="text-[11px] text-muted-foreground">{t("disk_unknown")}</p>
          )}
          {diskFull && (
            <p role="status" className="text-xs text-destructive">
              {t(disk?.unmeasured ? "disk_unmeasured_blocked" : "disk_full_blocked")}
            </p>
          )}
          {!diskFull && fraction >= 0.9 && (
            <p role="status" className="text-xs text-amber-700 dark:text-amber-400">
              {t("disk_warning")}
            </p>
          )}
        </div>
      </MetricTile>
    </section>
  );
}

export function ResourceUsage({
  name,
  state,
  cpu,
  memory,
  limitsPending = false,
  disk,
  diskFull,
}: {
  name: string;
  state: UsageState;
  cpu?: string;
  memory?: string;
  limitsPending?: boolean;
  disk?: ServerDiskUsage;
  diskFull?: boolean;
}) {
  const { t, i18n } = useTranslation("servers");
  const { data, error, reload } = useAsync(() => api.serverUsage(name), [name], { coalesce: true });
  usePolling(reload, 15_000);
  const live = state === "running" || state === "starting";
  const current =
    live && !error && data?.current && Date.parse(data.current.at) >= serverNow() - 45_000 ? data.current : null;
  const history = data?.history ?? [];
  const ended = state === "stopped" || state === "hibernated";
  const until = ended && history.length > 0 ? Date.parse(history[history.length - 1].at) : undefined;
  const cpuLimit = cpu?.endsWith("m") ? Number(cpu.slice(0, -1)) : Number(cpu) * 1000;
  const cpuValue = cpuUsage(t, current?.cpuMilli, cpu);
  const memoryValue = memoryUsage(current?.memoryBytes, memory);
  const footnoteKey = resolveUsageFootnoteKey(state, current !== null, history.length > 1);
  const metricsGuide = `https://docs.felismc.com${i18n.language.startsWith("zh") ? "" : "/en"}/operations/monitoring#server-resource-metrics`;

  return (
    <Card role="region" aria-label={t("usage_title")} className="shrink-0 overflow-hidden">
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-2">
        <CardTitle>{t("usage_title")}</CardTitle>
        <p className="text-[11px] text-muted-foreground">{t("usage_window")}</p>
      </CardHeader>
      <CardContent className="p-0">
        {error != null && <RefreshError error={error} className="m-3.5 mb-0" />}
        <div className="grid grid-cols-1 divide-y divide-border/60 md:grid-cols-3 md:divide-x md:divide-y-0">
          <MetricTile label={t("usage_cpu")} value={cpuValue} muted={!current}>
            <AreaChart
              points={history.map((p) => ({ at: p.at, value: p.cpuMilli }))}
              label={t("usage_cpu_curve")}
              max={cpuLimit || 1000}
              idle={!live}
              until={until}
              format={(value) => cpuUsage(t, value, cpu)}
            />
          </MetricTile>
          <MetricTile label={t("usage_memory")} value={memoryValue} muted={!current}>
            <AreaChart
              points={history.map((p) => ({ at: p.at, value: p.memoryBytes }))}
              label={t("usage_memory_curve")}
              max={memoryLimit(memory) ?? undefined}
              idle={!live}
              until={until}
              format={formatBytes}
            />
          </MetricTile>
          <DiskUsage disk={disk} diskFull={diskFull} />
        </div>
        <p aria-live="polite" className="border-t border-border/60 px-3.5 py-2 text-[11px] text-muted-foreground">
          {t(footnoteKey)} {limitsPending && t("usage_limits_pending")}
          {footnoteKey === "usage_unavailable" && (
            <a href={metricsGuide} target="_blank" rel="noopener noreferrer" className="ml-1 text-primary hover:underline">
              {t("usage_unavailable_help")}
            </a>
          )}
        </p>
      </CardContent>
    </Card>
  );
}
