import { Users, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { PHASE_COLOR, PHASE_KEY } from "@/components/phase.utils";
import { EmptyState } from "@/components/States";
import type { TagOption } from "@/components/TagFilterPopover";
import type { RuntimeConfig } from "@/lib/config";
import type { Phase } from "@/lib/types";
import { cn } from "@/lib/utils";
import { PHASES, selectable, type FleetStats, type UnifiedServer } from "./servers.utils";
import { ServerMobileCard, ServerRow, type RowSelection } from "./ServerRowItems";

interface FleetServersCardProps {
  serversCount: number;
  systemCount: number;
  visibleCount: number;
  paged: UnifiedServer[];
  stats: FleetStats;
  phaseFilter: Phase | "all";
  selectedTagItems: TagOption[];
  cfg: RuntimeConfig;
  isAdmin: boolean;
  isOwner: boolean;
  teamMode: boolean;
  selected: ReadonlySet<string>;
  selectionDisabled: boolean;
  onSelect: (names: readonly string[], on: boolean) => void;
  onPhaseFilterChange: (next: Phase | "all") => void;
  onToggleTag: (key: string) => void;
  onClearTags: () => void;
  onResetFilters: () => void;
  onReload: () => void;
}

export function FleetServersCard({
  serversCount,
  systemCount,
  visibleCount,
  paged,
  stats,
  phaseFilter,
  selectedTagItems,
  cfg,
  isAdmin,
  isOwner,
  teamMode,
  selected,
  selectionDisabled,
  onSelect,
  onPhaseFilterChange,
  onToggleTag,
  onClearTags,
  onResetFilters,
  onReload,
}: FleetServersCardProps) {
  const { t } = useTranslation(["ops", "servers"]);
  const showOwnership = !teamMode;
  const pageRows = paged.filter((s) => selectable(s, isAdmin));
  const pageAllSelected = pageRows.length > 0 && pageRows.every((s) => selected.has(s.name));
  const rowSelection = (s: UnifiedServer): RowSelection | undefined =>
    selectable(s, isAdmin)
      ? { checked: selected.has(s.name), disabled: selectionDisabled, onChange: (on) => onSelect([s.name], on) }
      : undefined;

  const totalText = t(systemCount > 0 ? "fleet_count_system" : "fleet_count", { count: serversCount, system: systemCount });
  const countText =
    visibleCount === serversCount ? totalText : t("fleet_count_filtered", { shown: visibleCount, total: serversCount });
  const noMatchTitle = isAdmin ? t("fleet_no_match_title") : t("servers:search_no_match");

  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-b border-border/60 px-3.5 py-2 text-xs text-muted-foreground">
        <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
          <span className="font-mono font-medium text-foreground tabular-nums">{countText}</span>
          <span className="text-border">·</span>
          <button
            type="button"
            onClick={() => onPhaseFilterChange(phaseFilter === "Running" ? "all" : "Running")}
            className={cn(
              "inline-flex items-center gap-1 rounded border border-transparent px-1.5 py-0.5",
              "transition-[color,background-color,border-color,scale] duration-150 ease-out hover:bg-accent active:scale-[0.97]",
              phaseFilter === "Running" && "border-border bg-accent font-medium text-foreground",
            )}
          >
            <span className="h-[5.5px] w-[5.5px] rounded-full" style={{ backgroundColor: PHASE_COLOR.Running }} />
            <span className="inline-flex flex-row-reverse items-center gap-1">
              <span className="font-mono font-medium text-foreground tabular-nums">{stats.counts.Running}</span>
              <div className="mt-1 inline" style={{ marginTop: 0 }}>{t("fleet_stat_running")}</div>
            </span>
          </button>
          {PHASES.filter((p) => p !== "Running" && stats.counts[p] > 0).map((p) => (
            <button
              key={p}
              type="button"
              onClick={() => onPhaseFilterChange(phaseFilter === p ? "all" : p)}
              className={cn(
                "inline-flex items-center gap-1 rounded border border-transparent px-1.5 py-0.5",
                "transition-[color,background-color,border-color,scale] duration-150 ease-out hover:bg-accent active:scale-[0.97]",
                phaseFilter === p && "border-border bg-accent font-medium text-foreground",
              )}
            >
              <span className="h-[5.5px] w-[5.5px] rounded-full" style={{ backgroundColor: PHASE_COLOR[p] }} />
              <span>{t(PHASE_KEY[p])}</span>
              <span className="font-mono font-medium text-foreground tabular-nums">{stats.counts[p]}</span>
            </button>
          ))}
          {stats.playersMax > 0 && (
            <>
              <span className="text-border">·</span>
              <span className="inline-flex items-center gap-1 font-mono tabular-nums">
                <Users className="h-3 w-3 opacity-75" />
                {stats.playersOnline} / {stats.playersMax}
              </span>
            </>
          )}
        </div>
        {selectedTagItems.length > 0 && (
          <div className="flex flex-wrap items-center gap-1">
            <span className="mr-0.5 text-[11px] text-muted-foreground">{t("servers:tags_label")}</span>
            {selectedTagItems.map(({ key, label }) => (
              <button
                key={key}
                type="button"
                aria-label={t("servers:tags_remove", { tag: label })}
                onClick={() => onToggleTag(key)}
                className={cn(
                  "inline-flex items-center gap-1 rounded border border-primary/35 bg-primary/15 px-1.5 py-0.5 text-[11px] font-medium leading-none text-primary",
                  "transition-[color,background-color,border-color,scale] duration-150 ease-out hover:bg-primary/20 active:scale-[0.96]",
                  "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40",
                )}
              >
                <span>{label}</span>
                <X className="h-2.5 w-2.5" aria-hidden="true" />
              </button>
            ))}
            {selectedTagItems.length > 1 && (
              <button
                type="button"
                onClick={onClearTags}
                className={cn(
                  "ml-1 text-[11px] text-muted-foreground transition-colors hover:text-foreground",
                  "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40",
                )}
              >
                {t("servers:tags_clear")}
              </button>
            )}
          </div>
        )}
      </div>

      {visibleCount === 0 ? (
        <div className="p-4">
          <EmptyState title={noMatchTitle} hint={t("fleet_no_match_hint")}>
            <Button variant="outline" size="sm" onClick={onResetFilters}>
              {t("servers:search_clear_btn")}
            </Button>
          </EmptyState>
        </div>
      ) : (
        <>
          <div className="space-y-3 p-3 lg:hidden">
            {pageRows.length > 0 && (
              <label className="flex w-fit cursor-pointer items-center gap-2 text-xs text-muted-foreground">
                <Checkbox
                  checked={pageAllSelected}
                  disabled={selectionDisabled}
                  onChange={(e) => onSelect(pageRows.map((s) => s.name), e.target.checked)}
                />
                {t("servers:select_page")}
              </label>
            )}
            <ul className="grid gap-3 md:grid-cols-2">
              {paged.map((s) => (
                <ServerMobileCard
                  key={s.name}
                  server={s}
                  cfg={cfg}
                  isAdmin={isAdmin}
                  isOwner={isOwner}
                  teamMode={teamMode}
                  select={rowSelection(s)}
                  onChanged={onReload}
                />
              ))}
            </ul>
          </div>
          <div className="hidden overflow-x-auto lg:block">
            <table className="w-full border-collapse text-xs">
              <thead>
                <tr className="whitespace-nowrap border-b border-border/60 bg-muted text-left text-[11px] text-muted-foreground">
                  <th className="w-7 py-2 pl-3 pr-0 font-normal">
                    <Checkbox
                      aria-label={t("servers:select_page")}
                      checked={pageAllSelected}
                      disabled={pageRows.length === 0 || selectionDisabled}
                      onChange={(e) => onSelect(pageRows.map((s) => s.name), e.target.checked)}
                    />
                  </th>
                  <th className="px-2.5 py-2 font-normal 2xl:px-3">{t("fleet_col_server")}</th>
                  <th className="px-2.5 py-2 font-normal 2xl:px-3">{t("fleet_col_status")}</th>
                  {isAdmin && showOwnership && <th className="px-2.5 py-2 font-normal 2xl:px-3">{t("fleet_col_owner")}</th>}
                  <th className="w-[1%] px-2.5 py-2 font-normal 2xl:px-3">{t("fleet_col_players")}</th>
                  <th className={cn("w-[1%] px-2.5 py-2 font-normal 2xl:px-3", isAdmin && "hidden xl:table-cell")}>
                    {t("servers:usage_cpu")} / {t("servers:usage_memory")}
                  </th>
                  {isAdmin && (
                    <th className="hidden w-[1%] py-2 pl-2.5 pr-5 font-normal min-[87.5rem]:table-cell 2xl:pl-3 2xl:pr-6">
                      {t("fleet_col_endpoint")}
                    </th>
                  )}
                  <th className="w-[1%] py-2 pl-6 pr-3 text-right font-normal 2xl:pl-8 2xl:pr-3.5">
                    {t("fleet_col_actions")}
                  </th>
                </tr>
              </thead>
              <tbody>
                {paged.map((s) => (
                  <ServerRow
                    key={s.name}
                    server={s}
                    cfg={cfg}
                    isAdmin={isAdmin}
                    isOwner={isOwner}
                    teamMode={teamMode}
                    select={rowSelection(s)}
                    onChanged={onReload}
                  />
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </Card>
  );
}
