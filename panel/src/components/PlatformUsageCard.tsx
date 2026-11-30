import { Activity, ArrowRight, Cpu, MemoryStick, type LucideIcon } from "lucide-react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { AreaChart } from "@/components/AreaChart";
import { MetricTile } from "@/components/MetricTile";
import { ErrorState, Loading, RefreshError } from "@/components/States";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { formatBytes } from "@/lib/format";
import { useAsync, usePolling } from "@/lib/hooks";
import {
  extractIoLatencySeries,
  formatLatencyMs,
  formatPressurePct,
  ioLatencyTone,
  type UsageTone,
} from "@/lib/resourceUsage";
import { useTier } from "@/lib/tier";
import type { NodeUsage } from "@/lib/types";
import { cn } from "@/lib/utils";

const POLL_MS = 15_000;

type ChartMetric = "cpuMilli" | "memoryBytes";

const IO_TONE_VIEW: Record<
  UsageTone,
  { metricTone?: "warn" | "danger"; badgeVariant: "muted" | "warning" | "destructive"; textClass: string }
> = {
  default: { badgeVariant: "muted", textClass: "" },
  warn: { metricTone: "warn", badgeVariant: "warning", textClass: "text-amber-600 dark:text-amber-400" },
  danger: { metricTone: "danger", badgeVariant: "destructive", textClass: "text-destructive" },
};

const AUDIT_LINK_CLASS = [
  "group inline-flex h-6 items-center gap-1 rounded-md border border-border bg-card px-2",
  "text-[11px] font-medium text-foreground transition-[color,background-color,border-color,transform]",
  "duration-150 ease-out hover:border-muted-foreground/30 hover:bg-accent/70 active:scale-[0.98]",
].join(" ");

const cores = (milli: number) => (milli / 1000).toFixed(2);

/** distributed shows the per-node table; on a single node it would repeat the totals. */
export function PlatformUsageCard({ distributed, className }: { distributed: boolean; className?: string }) {
  const { t } = useTranslation("dashboard");
  const { isOwner } = useTier();
  const usage = useAsync(() => api.fleetUsage(), [], { coalesce: true });
  usePolling(usage.reload, POLL_MS);
  const data = usage.data;
  const current = data?.current ?? null;
  const history = data?.history ?? [];

  const metrics: { metric: ChartMetric; icon: LucideIcon; label: string; curve: string; value: string | null }[] = [
    {
      metric: "cpuMilli",
      icon: Cpu,
      label: t("platform_cpu"),
      curve: t("platform_cpu_curve"),
      value: current && t("platform_cpu_value", { cores: cores(current.cpuMilli) }),
    },
    {
      metric: "memoryBytes",
      icon: MemoryStick,
      label: t("platform_memory"),
      curve: t("platform_memory_curve"),
      value: current && formatBytes(current.memoryBytes),
    },
  ];

  const ioLatency = current?.ioLatencyMs;
  const ioPressure = current?.ioPressurePct;
  const ioTone = ioLatencyTone(ioLatency, ioPressure);
  const ioPoints = extractIoLatencySeries(history);

  return (
    <Card className={cn("flex flex-col overflow-hidden", className)}>
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-2">
        <CardTitle>{t("platform_title")}</CardTitle>
        <p className="text-[11px] text-muted-foreground">{t("platform_window")}</p>
      </CardHeader>
      <CardContent className="flex flex-1 flex-col p-0">
        {!data ? (
          <div className="p-4">
            {usage.error ? <ErrorState error={usage.error} onRetry={usage.reload} /> : <Loading />}
          </div>
        ) : (
          <>
            {usage.error != null && <RefreshError error={usage.error} className="m-3.5 mb-0" />}
            <div className="grid flex-1 grid-cols-1 divide-y divide-border/60 md:grid-cols-3 md:divide-x md:divide-y-0">
              {metrics.map(({ metric, icon, label, curve, value }) => (
                <MetricTile
                  key={metric}
                  icon={icon}
                  label={label}
                  value={value ?? t("platform_no_data")}
                  muted={value === null}
                >
                  <AreaChart points={history.map((p) => ({ at: p.at, value: p[metric] }))} label={curve} />
                </MetricTile>
              ))}
              <MetricTile
                icon={Activity}
                label={t("platform_io_latency")}
                muted={ioLatency == null}
                tone={IO_TONE_VIEW[ioTone].metricTone}
                value={<IoLatencyValue latencyMs={ioLatency} pressurePct={ioPressure} tone={ioTone} />}
              >
                <AreaChart
                  points={ioPoints}
                  label={t("platform_io_curve")}
                  tone={ioTone}
                  idle={current != null && ioLatency == null && ioPoints.length === 0}
                />
              </MetricTile>
            </div>

            <PlatformSummaryBar
              running={current ? current.running : null}
              loginFailures24h={data.loginFailures24h}
              isOwner={isOwner}
            />

            {distributed && (
              <section aria-labelledby="platform-nodes" className="space-y-2 border-t border-border/60 p-3.5">
                <h3 id="platform-nodes" className="text-xs font-medium text-muted-foreground">
                  {t("platform_nodes_title")}
                </h3>
                {data.nodes.length === 0 ? (
                  <p className="text-xs text-muted-foreground">{t("platform_nodes_empty")}</p>
                ) : (
                  <div className="overflow-x-auto rounded-md border border-border/75">
                    <NodeTable nodes={data.nodes} />
                  </div>
                )}
              </section>
            )}
          </>
        )}
      </CardContent>
    </Card>
  );
}

function IoLatencyValue({
  latencyMs,
  pressurePct,
  tone,
}: {
  latencyMs?: number;
  pressurePct?: number;
  tone: UsageTone;
}) {
  const { t } = useTranslation("dashboard");
  if (latencyMs == null) return t("platform_no_data");
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <span>{formatLatencyMs(latencyMs)}</span>
      {pressurePct != null && (
        <Badge variant={IO_TONE_VIEW[tone].badgeVariant}>
          {t("platform_io_pressure", { pct: formatPressurePct(pressurePct) })}
        </Badge>
      )}
    </span>
  );
}

function PlatformSummaryBar({
  running,
  loginFailures24h,
  isOwner,
}: {
  running: number | null;
  loginFailures24h: number;
  isOwner: boolean;
}) {
  const { t } = useTranslation("dashboard");
  const failuresClass = loginFailures24h > 0 ? "text-amber-600 dark:text-amber-400" : "text-foreground";
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 bg-muted/35 px-3.5 py-2 text-xs text-muted-foreground">
      <span className="inline-flex items-center gap-1.5">
        <span>{t("platform_running")}</span>
        <span className="font-mono font-semibold text-foreground tabular-nums">
          {running != null ? String(running) : "—"}
        </span>
      </span>
      <div className="flex flex-wrap items-center gap-2">
        <span className="inline-flex items-center gap-1.5">
          <span>{t("platform_login_failures")}</span>
          <span className={cn("font-mono font-semibold tabular-nums", failuresClass)}>
            {loginFailures24h}
          </span>
        </span>
        {isOwner && (
          <Link to="/admin/audit" className={AUDIT_LINK_CLASS}>
            {t("platform_view_audit")}
            <ArrowRight
              className="h-3 w-3 transition-transform duration-150 ease-out group-hover:translate-x-0.5"
              aria-hidden="true"
            />
          </Link>
        )}
      </div>
    </div>
  );
}

function NodeIoCellValue({ latencyMs, pressurePct }: { latencyMs?: number; pressurePct?: number }) {
  if (latencyMs == null) {
    return <span className="text-muted-foreground">—</span>;
  }
  const tone = ioLatencyTone(latencyMs, pressurePct);
  return (
    <span className={IO_TONE_VIEW[tone].textClass}>
      {formatLatencyMs(latencyMs)}
      {pressurePct != null && (
        <span className="text-muted-foreground"> · {formatPressurePct(pressurePct)}</span>
      )}
    </span>
  );
}

function NodeTable({ nodes }: { nodes: NodeUsage[] }) {
  const { t } = useTranslation("dashboard");
  const headClass = "font-medium";
  const cellClass = "block px-0 py-0 font-mono text-xs tabular-nums md:table-cell md:px-3.5 md:py-2";
  const mobileLabel = (key: string) => (
    <span className="text-[11px] font-sans text-muted-foreground md:hidden">
      {t("common:label_prefix", { label: t(key) })}
    </span>
  );

  return (
    <Table responsive="stack" className="block text-xs md:table">
      <TableHeader className="hidden md:table-header-group">
        <TableRow className="hover:bg-transparent">
          <TableHead className={headClass}>{t("platform_col_node")}</TableHead>
          <TableHead className={headClass}>{t("platform_col_cpu")}</TableHead>
          <TableHead className={headClass}>{t("platform_col_memory")}</TableHead>
          <TableHead className={headClass}>{t("platform_col_io_latency")}</TableHead>
          <TableHead className={headClass}>{t("platform_col_running")}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody className="block divide-border/50 md:table-row-group">
        {nodes.map((node) => (
          <TableRow
            key={node.name}
            className="block space-y-0.5 px-3.5 py-2 md:table-row md:space-y-0 md:p-0"
          >
            <TableCell className="block break-all px-0 py-0 font-medium md:table-cell md:px-3.5 md:py-2">
              {node.name}
            </TableCell>
            <TableCell className={cellClass}>
              {mobileLabel("platform_col_cpu")}
              {t("platform_cpu_value", { cores: cores(node.cpuMilli) })}
            </TableCell>
            <TableCell className={cellClass}>
              {mobileLabel("platform_col_memory")}
              {formatBytes(node.memoryBytes)}
            </TableCell>
            <TableCell className={cellClass}>
              {mobileLabel("platform_col_io_latency")}
              <NodeIoCellValue latencyMs={node.ioLatencyMs} pressurePct={node.ioPressurePct} />
            </TableCell>
            <TableCell className={cellClass}>
              {mobileLabel("platform_col_running")}
              {node.running}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}
