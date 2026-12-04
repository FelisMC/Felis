import { useMemo, useState } from "react";
import { Network, RefreshCw, Users, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { SearchInput } from "@/components/SearchInput";
import { Select, SelectTrigger, SelectValue, SelectContent, SelectItem } from "@/components/ui/select";
import { PHASE_KEY, PHASE_COLOR, shownPhase } from "@/components/PhaseBadge";
import { Loading, ErrorState, EmptyState, RefreshError } from "@/components/States";
import { Pagination } from "@/components/Pagination";
import { useToast } from "@/components/Toaster";
import { DistributedNodes } from "@/components/DistributedNodes";
import { CreateServerDialog } from "@/components/CreateServerDialog";
import { PageHeader } from "@/components/PageHeader";
import { TagFilterPopover, type TagOption } from "@/components/TagFilterPopover";
import { api, humanizeError } from "@/lib/api";
import { RefreshContext, useAsync, useConfig, usePageRefresh, usePolling } from "@/lib/hooks";
import { isDisabledLobbyServer } from "@/lib/capabilities";
import { useCapabilities } from "@/lib/features";
import { useTier } from "@/lib/tier";
import { matchScore } from "@/lib/fuzzy";
import type { FleetServer, Phase, MyServerView } from "@/lib/types";
import { cn } from "@/lib/utils";
import { compareBy, labelOrder, PAGE_SIZE_KEY, PAGE_SIZES, PHASES, savedPageSize, selectable, SORT_KEYS, SORT_LABEL, type SortKey, type UnifiedServer } from "./servers.utils";
import { BatchBar, type BatchKind, type BatchOutcome, type BatchProgress } from "./BatchBar";
import { ServerMobileCard, ServerRow, type RowSelection } from "./ServerRowItems";

const REFRESH_MS = 10_000;

export function ServersPage() {
  const { t } = useTranslation(["ops", "servers"]);
  const { isAdmin, isOwner } = useTier();
  const caps = useCapabilities();
  const teamMode = caps.isTeamMode;
  const showOwnership = !teamMode;
  const cfg = useConfig();
  const toast = useToast();

  const fetchFn = useMemo<() => Promise<FleetServer[] | MyServerView[]>>(
    () => (isAdmin ? api.fleet : api.myServers),
    [isAdmin],
  );
  const { data, error, loading, reload } = useAsync(fetchFn, [fetchFn]);
  const quota = useAsync(() => (isAdmin || teamMode ? Promise.resolve(null) : api.myServerQuota()), [isAdmin, teamMode]);
  const selfCreate =
    !isAdmin && quota.data && (quota.data.canCreate || quota.data.reason === "quota_full") ? quota.data : null;

  const [query, setQuery] = useState("");
  const [phaseFilter, setPhaseFilter] = useState<Phase | "all">("all");
  const [sort, setSort] = useState<SortKey>("name");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(savedPageSize);
  // Lower-case tag keys: the same tag in another letter case is one filter.
  const [tagFilter, setTagFilter] = useState<string[]>([]);
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
  const [progress, setProgress] = useState<BatchProgress | null>(null);
  const [outcomes, setOutcomes] = useState<BatchOutcome[] | null>(null);

  function changePageSize(next: number) {
    setPageSize(next);
    setPage(1);
    try {
      window.localStorage.setItem(PAGE_SIZE_KEY, String(next));
    } catch {
      // Keep the choice for this visit when browser storage is unavailable.
    }
  }

  function toggleTag(key: string) {
    setTagFilter((keys) => (keys.includes(key) ? keys.filter((k) => k !== key) : [...keys, key]));
    setPage(1);
  }

  function clearTags() {
    setTagFilter([]);
    setPage(1);
  }

  function select(names: readonly string[], on: boolean) {
    setSelected((current) => {
      const next = new Set(current);
      for (const name of names) {
        if (on) next.add(name);
        else next.delete(name);
      }
      return next;
    });
  }

  usePolling(reload, REFRESH_MS);

  // Background polling must not disable the manual refresh button.
  const [refreshing, setRefreshing] = useState(false);
  if (refreshing && !loading) setRefreshing(false);
  const cards = usePageRefresh();
  const refresh = () => {
    setRefreshing(true);
    reload();
    cards.refresh();
  };

  const servers = useMemo<UnifiedServer[]>(() => {
    if (!data) return [];
    if (isAdmin) {
      return (data as FleetServer[])
        .filter((s) => !isDisabledLobbyServer(s.name, caps))
        .map((s) => ({
          cpu: s.cpu, memory: s.memory, cpuMilli: s.cpuMilli, memoryBytes: s.memoryBytes,
          name: s.name,
          nodeName: s.nodeName,
          displayName: s.displayName,
          subdomain: s.subdomain,
          phase: s.phase,
          ready: s.ready,
          desiredState: s.desiredState,
          diskFull: s.diskFull,
          autostartPolicy: s.autostartPolicy,
          playersOnline: s.playersOnline,
          playersMax: s.playersMax,
          playerCountUnknown: s.playerCountUnknown,
          autoRestarts: s.autoRestarts,
          startGaveUp: s.startGaveUp,
          owner: s.owner,
          endpointAddress: s.endpointAddress,
          claimable: s.claimable,
          owned: s.owned,
          ownerUnknown: s.ownerUnknown,
          system: s.system,
          retiring: s.retiring,
          tags: s.tags,
          protected: s.protected,
          accessRole: s.accessRole,
        }));
    } else {
      return (data as MyServerView[])
        .filter((s) => !isDisabledLobbyServer(s.name, caps))
        .map((s) => ({
          cpu: s.cpu, memory: s.memory, cpuMilli: s.cpuMilli, memoryBytes: s.memoryBytes,
          name: s.name,
          displayName: s.displayName,
          subdomain: s.subdomain,
          phase: s.phase ?? "Unknown",
          ready: s.phase === "Running",
          desiredState: s.desiredState,
          diskFull: s.diskFull,
          autostartPolicy: s.autostartPolicy,
          playersOnline: s.playersOnline,
          playersMax: s.playersMax,
          playerCountUnknown: s.playerCountUnknown,
          autoRestarts: s.autoRestarts,
          startGaveUp: s.startGaveUp,
          owner: s.owned ? t("servers:owned_filter_mine") || "me" : undefined,
          claimable: s.claimable,
          owned: s.owned,
          retiring: s.retiring,
          tags: s.tags,
          protected: s.protected,
          accessRole: s.accessRole,
        }));
    }
  }, [data, isAdmin, t, caps]);

  const availableTags = useMemo(() => {
    const map = new Map<string, TagOption>();
    for (const s of servers) {
      const seen = new Set<string>();
      for (const tag of s.tags ?? []) {
        const key = tag.toLowerCase();
        if (seen.has(key)) continue;
        seen.add(key);
        const existing = map.get(key);
        if (existing) existing.count += 1;
        else map.set(key, { key, label: tag, count: 1 });
      }
    }
    return [...map.values()].sort((a, b) => labelOrder.compare(a.label, b.label));
  }, [servers]);
  // A tag no server carries any more drops out of the filter instead of hiding every row.
  const activeTags = useMemo(
    () => tagFilter.filter((key) => availableTags.some((tag) => tag.key === key)),
    [tagFilter, availableTags],
  );
  const selectedTagItems = useMemo(
    () => availableTags.filter((tag) => activeTags.includes(tag.key)),
    [availableTags, activeTags],
  );

  const stats = useMemo(() => {
    const counts: Record<Phase, number> = {
      Running: 0,
      Starting: 0,
      Stopping: 0,
      Stopped: 0,
      Failed: 0,
      Unknown: 0,
      Hibernating: 0,
      Hibernated: 0,
    };
    let playersOnline = 0;
    let playersMax = 0;
    for (const s of servers) {
      const phase = shownPhase(s);
      if (counts[phase] !== undefined) counts[phase]++;
      else counts.Unknown++;
      playersOnline += s.playersOnline ?? 0;
      playersMax += s.playersMax ?? 0;
    }
    return { counts, playersOnline, playersMax, total: servers.length };
  }, [servers]);

  const visible = useMemo(() => {
    const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    const rowOk = (s: UnifiedServer) =>
      (phaseFilter === "all" || shownPhase(s) === phaseFilter) &&
      activeTags.every((key) => s.tags?.some((tag) => tag.toLowerCase() === key));
    const order = compareBy(sort);
    if (terms.length === 0) return servers.filter(rowOk).sort(order);
    const scored: { s: UnifiedServer; score: number }[] = [];
    for (const s of servers) {
      if (!rowOk(s)) continue;
      const score = matchScore([s.name, s.displayName ?? "", s.subdomain ?? "", s.owner ?? ""], terms);
      if (score >= 0) scored.push({ s, score });
    }
    // A search leads with the best match; the picked order ranks equal matches.
    scored.sort((a, b) => b.score - a.score || order(a.s, b.s));
    return scored.map((x) => x.s);
  }, [servers, query, phaseFilter, activeTags, sort]);

  const totalPages = Math.max(1, Math.ceil(visible.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const paged = visible.slice((safePage - 1) * pageSize, safePage * pageSize);

  // Only servers the current filters show count as selected, so a batch never reaches a hidden one.
  const picked = useMemo(
    () => visible.filter((s) => selected.has(s.name) && selectable(s, isAdmin)),
    [visible, selected, isAdmin],
  );
  const pageRows = paged.filter((s) => selectable(s, isAdmin));
  const pageAllSelected = pageRows.length > 0 && pageRows.every((s) => selected.has(s.name));
  const rowSelection = (s: UnifiedServer): RowSelection | undefined =>
    selectable(s, isAdmin)
      ? { checked: selected.has(s.name), disabled: progress !== null, onChange: (on) => select([s.name], on) }
      : undefined;

  async function runBatch(kind: BatchKind, targets: UnifiedServer[]) {
    setOutcomes(null);
    const done: BatchOutcome[] = [];
    for (const [i, s] of targets.entries()) {
      const label = s.displayName || s.name;
      setProgress({ current: i + 1, total: targets.length, label });
      try {
        await api[kind](s.name);
        done.push({ name: s.name, label, error: null });
      } catch (e) {
        done.push({ name: s.name, label, error: humanizeError(e) });
      }
    }
    setProgress(null);
    setOutcomes(done);
    select(done.filter((o) => o.error === null).map((o) => o.name), false);
    reload();
    const failed = done.filter((o) => o.error !== null).length;
    const summary = t("servers:batch_summary", { done: done.length - failed, failed });
    if (failed > 0) toast.error(summary);
    else toast.success(summary);
  }

  const showInitialLoading = loading && !data;
  const showInitialError = !!error && !data;

  return (
    <div className="space-y-4">
      <PageHeader
        icon={Network}
        title={isAdmin ? t("fleet_title") : t("servers:my_servers_title")}
        subtitle={isAdmin ? t("fleet_subtitle") : t("servers:my_servers_subtitle")}
        actions={
          <div className="flex items-center gap-2">
            <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
              <span className="h-[5.5px] w-[5.5px] rounded-full bg-primary animate-status-breathe" />
              {t("fleet_live")}
            </span>
            <Button
              variant="outline"
              size="sm"
              onClick={refresh}
              disabled={refreshing}
              aria-label={t("fleet_refresh")}
              title={t("fleet_refresh")}
            >
              <RefreshCw className={cn("h-3.5 w-3.5", refreshing && "animate-spin")} />
            </Button>
            {isAdmin && cfg && <CreateServerDialog cfg={cfg} onCreated={reload} />}
            {selfCreate && cfg && (
              <CreateServerDialog cfg={cfg} self={{ quota: selfCreate }} onCreated={() => { reload(); quota.reload(); }} />
            )}
          </div>
        }
      />

      {isAdmin && caps.isDistributed && (
        <RefreshContext.Provider value={cards.scope}>
          <DistributedNodes servers={Array.isArray(data) ? (data as FleetServer[]) : []} />
        </RefreshContext.Provider>
      )}

      {(() => {
        if (showInitialLoading) return <Loading />;
        if (showInitialError) return <ErrorState error={error} onRetry={reload} />;
        if (!cfg) return <Loading />;
        return (
          <>
            {error && <RefreshError error={error} />}

          <div className="flex flex-wrap items-center gap-2">
            <SearchInput
              value={query}
              onChange={(v) => {
                setQuery(v);
                setPage(1);
              }}
              placeholder={isAdmin ? t("fleet_search_placeholder") : t("servers:search_placeholder")}
            />
            <Select
              value={phaseFilter}
              onValueChange={(v) => {
                setPhaseFilter(v as Phase | "all");
                setPage(1);
              }}
            >
              <SelectTrigger className="w-[calc(50%-0.25rem)] sm:w-36" aria-label={t("fleet_filter_phase")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{t("fleet_filter_all")}</SelectItem>
                {PHASES.map((p) => (
                  <SelectItem key={p} value={p}>
                    {t(PHASE_KEY[p])}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {availableTags.length > 0 && (
              <TagFilterPopover
                tags={availableTags}
                selected={activeTags}
                onToggle={toggleTag}
                onClear={clearTags}
                className="w-[calc(50%-0.25rem)] sm:w-32"
              />
            )}
            <Select
              value={sort}
              onValueChange={(v) => {
                setSort(v as SortKey);
                setPage(1);
              }}
            >
              <SelectTrigger className="w-[calc(50%-0.25rem)] sm:w-36" aria-label={t("fleet_sort")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {SORT_KEYS.map((k) => (
                  <SelectItem key={k} value={k}>
                    {t(SORT_LABEL[k])}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select value={String(pageSize)} onValueChange={(v) => changePageSize(Number(v))}>
              <SelectTrigger className="w-[calc(50%-0.25rem)] sm:w-36" aria-label={t("servers:page_size_label")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {PAGE_SIZES.map((size) => (
                  <SelectItem key={size} value={String(size)}>
                    {t("servers:page_size_option", { size })}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          {(picked.length > 0 || progress !== null || outcomes !== null) && (
            <div className="animate-slide-down">
              <BatchBar
                picked={picked}
                progress={progress}
                outcomes={outcomes}
                onRun={(kind) => void runBatch(kind, picked)}
                onClear={() => setSelected(new Set())}
                onDismiss={() => setOutcomes(null)}
              />
            </div>
          )}

          {servers.length === 0 ? (
            <EmptyState
              title={isAdmin ? t("fleet_empty_title") : t("servers:no_servers_linked")}
              hint={isAdmin ? t("fleet_empty_hint") : t("servers:no_servers_hint")}
            />
          ) : (
            <>
              <Card className="overflow-hidden">
                <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-b border-border/60 px-3.5 py-2 text-xs text-muted-foreground">
                  <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
                    <span className="font-mono font-medium text-foreground tabular-nums">
                      {visible.length === servers.length
                        ? t("fleet_count", { count: servers.length })
                        : t("fleet_count_filtered", { shown: visible.length, total: servers.length })}
                    </span>
                    <span className="text-border">·</span>
                    <button
                      type="button"
                      onClick={() => {
                        setPhaseFilter(phaseFilter === "Running" ? "all" : "Running");
                        setPage(1);
                      }}
                      className={cn(
                        "inline-flex items-center gap-1 rounded border border-transparent px-1.5 py-0.5",
                        "transition-[color,background-color,border-color,transform] duration-150 ease-out hover:bg-accent active:scale-[0.97]",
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
                        onClick={() => {
                          setPhaseFilter(phaseFilter === p ? "all" : p);
                          setPage(1);
                        }}
                        className={cn(
                          "inline-flex items-center gap-1 rounded border border-transparent px-1.5 py-0.5",
                          "transition-[color,background-color,border-color,transform] duration-150 ease-out hover:bg-accent active:scale-[0.97]",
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
                      <span className="mr-0.5 text-[11px] text-muted-foreground">
                        {t("servers:tags_label")}
                      </span>
                      {selectedTagItems.map(({ key, label }) => (
                        <button
                          key={key}
                          type="button"
                          aria-label={t("servers:tags_remove", { tag: label })}
                          onClick={() => toggleTag(key)}
                          className={cn(
                            "inline-flex items-center gap-1 rounded border border-primary/35 bg-primary/15 px-1.5 py-0.5 text-[11px] font-medium leading-none text-primary",
                            "transition-[color,background-color,border-color,transform] duration-150 ease-out hover:bg-primary/20 active:scale-[0.96]",
                            "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40",
                          )}
                        >
                          <span>{label}</span>
                          <X className="h-2.5 w-2.5" aria-hidden="true" />
                        </button>
                      ))}
                      {selectedTagItems.length > 1 && (
                        <button
                          type="button"
                          onClick={clearTags}
                          className={cn(
                            "ml-1 text-[11px] text-muted-foreground transition-colors hover:text-foreground",
                            "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40",
                          )}
                        >
                          {t("servers:tags_clear")}
                        </button>
                      )}
                    </div>
                  )}
                </div>

                {visible.length === 0 ? (
                  <div className="p-4">
                    <EmptyState
                      title={isAdmin ? t("fleet_no_match_title") : t("servers:search_no_match")}
                      hint={t("fleet_no_match_hint")}
                    >
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => {
                          setQuery("");
                          setPhaseFilter("all");
                          setTagFilter([]);
                          setPage(1);
                        }}
                      >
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
                            disabled={progress !== null}
                            onChange={(e) => select(pageRows.map((s) => s.name), e.target.checked)}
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
                            onChanged={reload}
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
                                disabled={pageRows.length === 0 || progress !== null}
                                onChange={(e) => select(pageRows.map((s) => s.name), e.target.checked)}
                              />
                            </th>
                            <th className="px-2.5 py-2 font-normal 2xl:px-3">{t("fleet_col_server")}</th>
                            <th className="px-2.5 py-2 font-normal 2xl:px-3">{t("fleet_col_status")}</th>
                            {isAdmin && showOwnership && <th className="px-2.5 py-2 font-normal 2xl:px-3">{t("fleet_col_owner")}</th>}
                            <th className="w-[1%] px-2.5 py-2 font-normal 2xl:px-3">{t("fleet_col_players")}</th>
                            <th className={cn("w-[1%] px-2.5 py-2 font-normal 2xl:px-3", isAdmin && "hidden xl:table-cell")}>
                              {t("servers:usage_cpu")} / {t("servers:usage_memory")}
                            </th>
                            {isAdmin && <th className="hidden w-[1%] py-2 pl-2.5 pr-5 font-normal min-[1400px]:table-cell 2xl:pl-3 2xl:pr-6">{t("fleet_col_endpoint")}</th>}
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
                              onChanged={reload}
                            />
                          ))}
                        </tbody>
                      </table>
                    </div>
                  </>
                )}
              </Card>

              {totalPages > 1 && (
                <Pagination
                  page={safePage}
                  pageSize={pageSize}
                  total={visible.length}
                  onChange={setPage}
                />
              )}
            </>
          )}
          </>
        );
      })()}
    </div>
  );
}

export default ServersPage;
