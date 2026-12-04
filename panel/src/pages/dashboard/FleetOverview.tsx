import { useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { Terminal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { PHASE_COLOR, PhaseBadge, startFailure } from "@/components/PhaseBadge";
import { PlatformUsageCard } from "@/components/PlatformUsageCard";
import { FleetGrid } from "@/components/FleetGrid";
import type { RuntimeConfig } from "@/lib/config";
import { type AsyncState } from "@/lib/hooks";
import { cpuUsage, memoryUsage } from "@/lib/resourceUsage";
import { useEnterAnimation, useSlidingIndicator } from "@/lib/motion";
import { cn } from "@/lib/utils";
import type { MyServerView, WhitelistImage } from "@/lib/types";
import { LinkRow, RecentAudit, SummaryMetric } from "./DashboardWidgets";

type FocusTab = "attention" | "running" | "all";

function isAttention(s: MyServerView): boolean {
  return s.phase === "Failed" || s.phase === "Starting" || s.phase === "Stopping";
}

function FleetFocusCard({
  servers,
  cfg,
  isAdmin,
  compact = false,
}: {
  servers: MyServerView[];
  cfg: RuntimeConfig;
  isAdmin: boolean;
  compact?: boolean;
}) {
  const { t } = useTranslation(["dashboard", "ops", "servers"]);
  const attention = useMemo(() => servers.filter(isAttention), [servers]);
  const running = useMemo(() => servers.filter((s) => s.phase === "Running"), [servers]);
  const [picked, setPicked] = useState<FocusTab | null>(null);
  let defaultTab: FocusTab = "all";
  if (attention.length > 0) defaultTab = "attention";
  else if (running.length > 0) defaultTab = "running";
  const tab: FocusTab = picked ?? defaultTab;
  const rowsByTab: Record<FocusTab, MyServerView[]> = { attention, running, all: servers };
  const rows = rowsByTab[tab];
  const tabRowRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLUListElement>(null);
  const tabIndicator = useSlidingIndicator(tabRowRef, '[aria-pressed="true"]', `${tab}:${servers.length}`, "x");
  useEnterAnimation(listRef, tab, -4, 180, 0.5);

  const tabs: { key: FocusTab; label: string; count: number }[] = [
    { key: "attention", label: t("ops:fleet_stat_failed"), count: attention.length },
    { key: "running", label: t("dashboard:legend_running"), count: running.length },
    { key: "all", label: t("ops:fleet_filter_all"), count: servers.length },
  ];

  const colsClass = compact
    ? "sm:grid-cols-[minmax(0,1fr)_8.25rem_4.25rem_4.75rem] min-[1720px]:grid-cols-[minmax(0,1fr)_8.25rem_4.25rem_7.5rem_4.75rem]"
    : "sm:grid-cols-[minmax(0,1fr)_8.25rem_4.25rem_4.75rem] xl:grid-cols-[minmax(0,1fr)_8.25rem_4.25rem_7.5rem_4.75rem]";
  const resourceColClass = compact ? "hidden min-[1720px]:block" : "hidden xl:block";

  return (
    <Card className="flex h-full min-h-0 flex-col overflow-hidden">
      <CardHeader className="min-h-10 shrink-0 flex-row flex-wrap items-center justify-between gap-2 py-2">
        <div ref={tabRowRef} className="relative flex items-center gap-4">
          {tabIndicator.ready && (
            <span
              aria-hidden="true"
              className={cn(
                "pointer-events-none absolute -bottom-2 left-0 h-[1.5px] rounded-full bg-primary motion-reduce:transition-none",
                tabIndicator.animate && "transition-glide-x",
              )}
              style={{
                transform: `translateX(${tabIndicator.start}px)`,
                width: `${tabIndicator.size}px`,
              }}
            />
          )}
          {tabs.map((item) => {
            const active = tab === item.key;
            return (
              <button
                key={item.key}
                type="button"
                aria-pressed={active}
                onClick={() => setPicked(item.key)}
                className={cn(
                  "relative inline-flex items-center gap-1.5 pb-1 pt-0.5 text-xs transition-[color,transform] duration-150 ease-out active:scale-[0.97]",
                  active ? "font-medium text-foreground" : "text-muted-foreground hover:text-foreground",
                )}
              >
                <span>{item.label}</span>
                <span className="font-mono text-[11px] text-muted-foreground tabular-nums">{item.count}</span>
                {!tabIndicator.ready && (
                  <span
                    aria-hidden="true"
                    className={cn("absolute inset-x-0 -bottom-2 h-[1.5px]", active ? "bg-primary" : "bg-transparent")}
                  />
                )}
              </button>
            );
          })}
        </div>
      </CardHeader>
      <CardContent className="flex min-h-0 flex-1 flex-col p-0">
        {rows.length === 0 ? (
          <p className="px-3.5 py-6 text-center text-xs text-muted-foreground">
            {servers.length === 0 ? t("dashboard:no_servers_hint") : t("ops:fleet_no_match_title")}
          </p>
        ) : (
          <>
            <div className={cn("hidden shrink-0 items-center gap-3 border-b border-border/60 bg-muted px-3.5 py-2 text-[11px] text-muted-foreground sm:grid", colsClass)}>
              <span>{t("ops:fleet_col_server")}</span>
              <span>{t("ops:fleet_col_status")}</span>
              <span>{t("ops:fleet_col_players")}</span>
              <span className={resourceColClass}>{t("servers:usage_cpu")} / {t("servers:usage_memory")}</span>
              <span className="text-right">{t("ops:fleet_col_actions")}</span>
            </div>
            <ul
              ref={listRef}
              className={cn(
                "max-h-[248px] min-h-0 flex-1 divide-y divide-border/50 overflow-y-auto text-xs",
                compact ? "min-[1400px]:max-h-none" : "lg:max-h-none",
              )}
            >
              {rows.map((s) => {
                const phase = s.phase ?? "Unknown";
                const host = s.subdomain && cfg.rootDomain ? `${s.subdomain}.${cfg.rootDomain}` : s.name;
                const address = s.subdomain && cfg.rootDomain && cfg.gamePort && cfg.gamePort !== 25565 ? `${host}:${cfg.gamePort}` : host;
                const live = phase === "Running" || phase === "Starting" || phase === "Stopping";
                const cpu = cpuUsage(s.cpuMilli, s.cpu);
                const mem = memoryUsage(s.memoryBytes, s.memory);
                const resource = cpu !== "—" || mem !== "—" ? `${cpu} · ${mem}` : "—";
                const target = s.owned || isAdmin ? `/servers/${s.name}` : "/servers";
                return (
                  <li
                    key={s.name}
                    className={cn("grid grid-cols-1 items-center gap-2 px-3.5 py-2 transition-colors hover:bg-accent/40 sm:gap-3", colsClass)}
                  >
                    <div className="min-w-0">
                      <Link to={target} className="block truncate font-medium text-foreground transition-colors hover:text-primary hover:underline">
                        {s.displayName || s.name}
                      </Link>
                      <div className="truncate font-mono text-[10.5px] text-muted-foreground">{address}</div>
                    </div>
                    <div>
                      <PhaseBadge phase={phase} failure={startFailure(s)} autoRestarts={s.autoRestarts} />
                    </div>
                    <div className="font-mono text-muted-foreground tabular-nums">
                      {live ? `${s.playersOnline} / ${s.playersMax}` : "—"}
                    </div>
                    <div className={cn("truncate font-mono text-[11px] text-muted-foreground tabular-nums", resourceColClass)} title={resource}>
                      {resource}
                    </div>
                    <div className="flex justify-end">
                      {s.owned || isAdmin ? (
                        <Button variant="outline" size="sm" asChild className="h-6 px-2 text-[11px]">
                          <Link to={`/servers/${s.name}`}>
                            <Terminal />
                            {t("servers:console")}
                          </Link>
                        </Button>
                      ) : (
                        <Button variant="outline" size="sm" asChild className="h-6 px-2 text-[11px]">
                          <Link to="/servers">{t("dashboard:manage")}</Link>
                        </Button>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          </>
        )}
      </CardContent>
    </Card>
  );
}

export function FleetView({
  cfg,
  servers,
  counts,
  link,
  images,
  customImages,
  teamMode,
  isAdmin,
  isOwner,
  distributed,
  onboarding,
}: {
  cfg: RuntimeConfig;
  servers: MyServerView[];
  counts: { total: number; running: number; players: number };
  link: AsyncState<{ linked: boolean }>;
  images: WhitelistImage[] | null;
  customImages: boolean;
  teamMode: boolean;
  isAdmin: boolean;
  isOwner: boolean;
  distributed: boolean;
  onboarding?: React.ReactNode;
}) {
  const { t } = useTranslation("dashboard");

  const statusStats = useMemo(() => {
    let running = 0;
    let starting = 0;
    let stopping = 0;
    let stopped = 0;
    let hibernated = 0;
    let failed = 0;
    let unknown = 0;
    let maxPlayers = 0;

    servers.forEach((s) => {
      if (s.phase === "Running") running++;
      else if (s.phase === "Starting") starting++;
      else if (s.phase === "Stopping") stopping++;
      else if (s.phase === "Stopped") stopped++;
      else if (s.phase === "Hibernated" || s.phase === "Hibernating") hibernated++;
      else if (s.phase === "Failed") failed++;
      else unknown++;

      maxPlayers += s.playersMax ?? 0;
    });

    return {
      running,
      starting,
      stopping,
      stopped,
      hibernated,
      failed,
      unknown,
      maxPlayers,
    };
  }, [servers]);

  const loadPercentage = statusStats.maxPlayers > 0
    ? Math.round((counts.players / statusStats.maxPlayers) * 100)
    : 0;

  const imageCount = (keep: (img: WhitelistImage) => boolean) =>
    images ? images.filter(keep).length : "—";
  const totalImagesCount = imageCount(() => true);
  const builtImagesCount = imageCount((img) => img.source === "built" || !img.source);
  const externalImagesCount = imageCount((img) => img.source === "external");

  const ownedServersCount = useMemo(
    () => servers.filter((s) => s.owned).length,
    [servers],
  );
  const claimableServersCount = useMemo(
    () => servers.filter((s) => s.claimable).length,
    [servers],
  );

  const runningRatio = useMemo(
    () => (servers.length > 0 ? Math.round((statusStats.running / servers.length) * 100) : 0),
    [servers, statusStats.running],
  );
  const stoppedRatio = useMemo(
    () => (servers.length > 0 ? Math.round((statusStats.stopped / servers.length) * 100) : 0),
    [servers, statusStats.stopped],
  );
  const failedRatio = useMemo(
    () => (servers.length > 0 ? Math.round((statusStats.failed / servers.length) * 100) : 0),
    [servers, statusStats.failed],
  );

  const legendItems = [
    { key: "legend_running", count: statusStats.running, ratio: runningRatio, color: PHASE_COLOR.Running, pulse: false, always: true },
    { key: "legend_starting", count: statusStats.starting, ratio: null, color: PHASE_COLOR.Starting, pulse: true, always: true },
    { key: "legend_stopping", count: statusStats.stopping, ratio: null, color: PHASE_COLOR.Stopping, pulse: true, always: false },
    { key: "legend_failed", count: statusStats.failed, ratio: failedRatio, color: PHASE_COLOR.Failed, pulse: false, always: true },
    { key: "legend_hibernated", count: statusStats.hibernated, ratio: null, color: PHASE_COLOR.Hibernated, pulse: false, always: false },
    { key: "legend_stopped", count: statusStats.stopped, ratio: stoppedRatio, color: PHASE_COLOR.Stopped, pulse: false, always: true },
    { key: "legend_unknown", count: statusStats.unknown, ratio: null, color: PHASE_COLOR.Unknown, pulse: false, always: false },
  ].filter((item) => item.always || item.count > 0);

  const specs = [
    ...(customImages
      ? [
          { label: t("spec_images_total"), value: totalImagesCount, tone: "text-foreground" },
          { label: t("spec_images_built"), value: builtImagesCount, tone: "text-foreground" },
          { label: t("spec_images_external"), value: externalImagesCount, tone: "text-foreground" },
        ]
      : []),
    { label: t("spec_servers_total"), value: counts.total, tone: "text-foreground" },
    ...(!teamMode
      ? [
          { label: t("spec_servers_owned"), value: ownedServersCount, tone: "text-foreground" },
          { label: t("spec_servers_claimable"), value: claimableServersCount, tone: "text-foreground" },
        ]
      : []),
    { label: t("spec_running_ratio"), value: `${runningRatio}%`, tone: "text-primary" },
    { label: t("spec_stopped_ratio"), value: `${stoppedRatio}%`, tone: "text-muted-foreground" },
    { label: t("spec_failed_ratio"), value: `${failedRatio}%`, tone: statusStats.failed > 0 ? "text-destructive" : "text-muted-foreground" },
  ];

  const fleetOverviewCard = (
    <Card className="flex h-full flex-col overflow-hidden">
      <CardHeader className="min-h-10 flex-row items-center justify-between gap-2 py-2">
        <CardTitle>{t("fleet")}</CardTitle>
        <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
          {t("instances_count", { count: servers.length })}
        </span>
      </CardHeader>
      <CardContent className="flex flex-1 flex-col p-0">
        <div className="flex-1 border-b border-border/60 bg-muted/50">
          <FleetGrid servers={servers} />
        </div>
        <div className="divide-y divide-border/50 text-xs">
          {legendItems.map(({ key, count, ratio, color, pulse }) => (
            <div key={key} className="flex items-center justify-between px-3.5 py-2">
              <span className="inline-flex items-center gap-2 text-muted-foreground">
                <span
                  className={`h-[5.5px] w-[5.5px] rounded-full ${pulse && count > 0 ? "animate-status-breathe" : ""}`}
                  style={{ backgroundColor: color }}
                />
                {t(key)}
              </span>
              <span className="font-mono text-foreground tabular-nums">
                {count}
                {ratio !== null && servers.length > 0 && (
                  <span className="ml-1.5 text-[10.5px] text-muted-foreground">{ratio}%</span>
                )}
              </span>
            </div>
          ))}
        </div>
      </CardContent>
    </Card>
  );

  const systemSpecsCard = (
    <Card className="flex h-full flex-col overflow-hidden">
      <CardHeader>
        <CardTitle>{t("system_specs")}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-1 flex-col divide-y divide-border/50 p-0">
        <LinkRow link={link} staff={isAdmin} />
        {isAdmin && (
          <div className="grid flex-1 grid-cols-2 text-xs">
            {specs.map((item, idx) => {
              const spanFull = idx === specs.length - 1 && specs.length % 2 === 1;
              return (
                <div
                  key={item.label}
                  className={cn(
                    "flex items-center justify-between gap-2 space-y-1 border-t border-border/50 px-3 py-2 [&>*]:!mt-0",
                    idx < 2 && "border-t-0",
                    !spanFull && idx % 2 === 1 && "border-l border-border/50",
                    spanFull && "col-span-2",
                  )}
                >
                  <span className="truncate text-muted-foreground">{item.label}</span>
                  <span className={`shrink-0 font-mono font-medium tabular-nums ${item.tone}`}>{item.value}</span>
                </div>
              );
            })}
          </div>
        )}
      </CardContent>
    </Card>
  );

  return (
    <div className="flex flex-col gap-4 lg:min-h-0 lg:flex-1">
      {onboarding}
      <div className="grid shrink-0 grid-cols-2 gap-4 py-0.5 sm:grid-cols-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_320px]">
        <SummaryMetric
          label={t("stat_servers")}
          value={counts.total}
          pct={counts.total > 0 ? 100 : 0}
        />
        <SummaryMetric
          label={t("stat_running")}
          value={counts.running}
          suffix={`/ ${counts.total}`}
          pct={runningRatio}
          tone="accent"
        />
        <SummaryMetric
          label={t("legend_failed")}
          value={statusStats.failed}
          suffix={counts.total > 0 ? `/ ${counts.total}` : undefined}
          pct={failedRatio}
          tone={statusStats.failed > 0 ? "danger" : "default"}
        />
        <SummaryMetric
          label={t("stat_players_online")}
          value={counts.players}
          suffix={statusStats.maxPlayers > 0 ? `/ ${statusStats.maxPlayers}` : undefined}
          pct={loadPercentage}
          tone="accent"
        />
      </div>

      <div className="grid grid-cols-1 items-stretch gap-4 lg:min-h-[324px] lg:flex-1 lg:grid-cols-[minmax(0,1fr)_320px] lg:grid-rows-[minmax(0,1fr)]">
        <div
          className={cn(
            "grid min-h-0 min-w-0 grid-cols-1 items-stretch gap-4",
            isOwner
              ? "min-[1400px]:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)] min-[1400px]:grid-rows-[minmax(0,1fr)]"
              : "lg:grid-rows-[minmax(0,1fr)]",
          )}
        >
          <div className="min-h-0 min-w-0">
            <FleetFocusCard servers={servers} cfg={cfg} isAdmin={isAdmin} compact={isOwner} />
          </div>
          {isOwner && (
            <div className="min-h-0 min-w-0">
              <RecentAudit />
            </div>
          )}
        </div>
        <div className="min-h-0 min-w-0">{fleetOverviewCard}</div>
      </div>

      {isAdmin ? (
        <div className="grid shrink-0 grid-cols-1 items-stretch gap-4 lg:grid-cols-[minmax(0,1fr)_320px]">
          <div className="min-w-0">
            <PlatformUsageCard distributed={distributed} className="h-full" />
          </div>
          <div className="min-w-0">{systemSpecsCard}</div>
        </div>
      ) : (
        <div className="shrink-0">{systemSpecsCard}</div>
      )}
    </div>
  );
}
