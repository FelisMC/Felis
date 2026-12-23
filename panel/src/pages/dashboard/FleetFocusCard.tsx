import { useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { Terminal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { PhaseBadge } from "@/components/PhaseBadge";
import { startFailure } from "@/components/phase.utils";
import type { RuntimeConfig } from "@/lib/config";
import { cpuUsage, memoryUsage } from "@/lib/resourceUsage";
import { useEnterAnimation, useSlidingIndicator } from "@/lib/motion";
import { cn } from "@/lib/utils";
import type { MyServerView } from "@/lib/types";

type FocusTab = "attention" | "running" | "all";

function isAttention(s: MyServerView): boolean {
  return s.phase === "Failed" || s.phase === "Starting" || s.phase === "Stopping";
}

function emptyKey(serverCount: number, quietEmpty: boolean) {
  if (serverCount > 0) return "ops:fleet_no_match_title";
  return quietEmpty ? "dashboard:fleet_flat_empty" : "dashboard:no_servers_hint";
}

export function FleetFocusCard({
  servers,
  cfg,
  isAdmin,
  compact = false,
  quietEmpty = false,
}: {
  servers: MyServerView[];
  cfg: RuntimeConfig;
  isAdmin: boolean;
  compact?: boolean;
  /** Set when an onboarding card above already explains how to get a first server. */
  quietEmpty?: boolean;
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
    { key: "attention", label: t("ops:fleet_stat_attention"), count: attention.length },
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
            {t(emptyKey(servers.length, quietEmpty))}
          </p>
        ) : (
          <>
            <div
              className={cn(
                "hidden shrink-0 items-center gap-3 border-b border-border/60 bg-muted px-3.5 py-2 text-[11px] text-muted-foreground sm:grid",
                colsClass,
              )}
            >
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
                const address =
                  s.subdomain && cfg.rootDomain && cfg.gamePort && cfg.gamePort !== 25565
                    ? `${host}:${cfg.gamePort}`
                    : host;
                const live = phase === "Running" || phase === "Starting" || phase === "Stopping";
                const cpu = cpuUsage(t, s.cpuMilli, s.cpu);
                const mem = memoryUsage(s.memoryBytes, s.memory);
                const resource = cpu !== "—" || mem !== "—" ? `${cpu} · ${mem}` : "—";
                const target = s.owned || isAdmin ? `/servers/${s.name}` : "/servers";
                return (
                  <li
                    key={s.name}
                    className={cn(
                      "grid grid-cols-1 items-center gap-2 px-3.5 py-2 transition-colors hover:bg-accent/40 sm:gap-3",
                      colsClass,
                    )}
                  >
                    <div className="min-w-0">
                      <Link
                        to={target}
                        className="block truncate font-medium text-foreground transition-colors hover:text-primary hover:underline"
                      >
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
                    <div
                      className={cn("truncate font-mono text-[11px] text-muted-foreground tabular-nums", resourceColClass)}
                      title={resource}
                    >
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
