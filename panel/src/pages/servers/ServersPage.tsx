import { useEffect, useMemo, useRef, useState } from "react";
import { RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { SearchInput } from "@/components/SearchInput";
import { Select, SelectTrigger, SelectValue, SelectContent, SelectItem } from "@/components/ui/select";
import { PHASE_KEY } from "@/components/phase.utils";
import { Loading, ErrorState, EmptyState, RefreshError } from "@/components/States";
import { Pagination } from "@/components/Pagination";
import { useToast } from "@/components/Toaster";
import { DistributedNodes } from "@/components/DistributedNodes";
import { CreateBlockedNote } from "@/components/create-server/CreateBlockedNote";
import { createBlock } from "@/components/create-server/createAccess.utils";
import { CreateServerDialog } from "@/components/CreateServerDialog";
import { InlineError } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { TagFilterPopover } from "@/components/TagFilterPopover";
import { api, humanizeError } from "@/lib/api";
import { RefreshContext, useAsync, useConfig, usePageRefresh, usePolling } from "@/lib/hooks";
import { useCapabilities } from "@/lib/features";
import { useTier } from "@/lib/tier";
import type { Phase } from "@/lib/types";
import { cn } from "@/lib/utils";
import {
  collectAvailableTags,
  computeFleetStats,
  filterAndSortServers,
  ownedNames,
  PAGE_SIZE_KEY,
  PAGE_SIZES,
  PHASES,
  savedPageSize,
  selectable,
  SORT_KEYS,
  SORT_LABEL,
  toUnifiedServers,
  type ServerList,
  type SortKey,
  type UnifiedServer,
} from "./servers.utils";
import { BatchBar, type BatchKind, type BatchOutcome, type BatchProgress } from "./BatchBar";
import { FleetServersCard } from "./FleetServersCard";

const REFRESH_MS = 10_000;

export function ServersPage() {
  const { t } = useTranslation(["ops", "servers"]);
  const { isAdmin, isOwner } = useTier();
  const caps = useCapabilities();
  const teamMode = caps.isTeamMode;
  const cfg = useConfig();
  const toast = useToast();

  const { data, error, loading, reload } = useAsync<ServerList>(
    () =>
      isAdmin
        ? api.fleet().then((servers) => ({ kind: "fleet" as const, servers }))
        : api.myServers().then((servers) => ({ kind: "mine" as const, servers })),
    [isAdmin],
    { coalesce: true },
  );
  const quota = useAsync(() => (isAdmin || teamMode ? Promise.resolve(null) : api.myServerQuota()), [isAdmin, teamMode]);
  const selfCreate =
    !isAdmin && quota.data && (quota.data.canCreate || quota.data.reason === "quota_full") ? quota.data : null;
  const blocked = isAdmin ? null : createBlock(caps.loaded, teamMode, quota.data);
  const reloadQuota = quota.reload;
  const reloadAll = () => {
    reload();
    reloadQuota();
  };

  const owned = data?.kind === "mine" ? ownedNames(data.servers) : null;
  const countedRef = useRef<string | null>(null);
  useEffect(() => {
    if (owned === null) return;
    if (countedRef.current !== null && countedRef.current !== owned) reloadQuota();
    countedRef.current = owned;
  }, [owned, reloadQuota]);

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
    reloadAll();
    cards.refresh();
  };

  const mineLabel = t("servers:owned_filter_mine");
  const servers = useMemo(() => toUnifiedServers(data, caps, mineLabel), [data, caps, mineLabel]);

  const availableTags = useMemo(() => collectAvailableTags(servers), [servers]);
  // A tag no server carries any more drops out of the filter instead of hiding every row.
  const activeTags = useMemo(
    () => tagFilter.filter((key) => availableTags.some((tag) => tag.key === key)),
    [tagFilter, availableTags],
  );
  const selectedTagItems = useMemo(
    () => availableTags.filter((tag) => activeTags.includes(tag.key)),
    [availableTags, activeTags],
  );

  const stats = useMemo(() => computeFleetStats(servers), [servers]);

  const visible = useMemo(
    () => filterAndSortServers(servers, query, phaseFilter, activeTags, sort),
    [servers, query, phaseFilter, activeTags, sort],
  );

  const totalPages = Math.max(1, Math.ceil(visible.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const paged = visible.slice((safePage - 1) * pageSize, safePage * pageSize);

  // Only servers the current filters show count as selected, so a batch never reaches a hidden one.
  const picked = useMemo(
    () => visible.filter((s) => selected.has(s.name) && selectable(s, isAdmin)),
    [visible, selected, isAdmin],
  );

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
            {isAdmin && cfg && <CreateServerDialog cfg={cfg} onOutcomeUnknown={reload} />}
            {selfCreate && cfg && <CreateServerDialog cfg={cfg} self={{ quota: selfCreate }} onOutcomeUnknown={reloadAll} />}
          </div>
        }
      />

      {blocked && <CreateBlockedNote block={blocked} quota={quota.data} />}
      {quota.error != null && !quota.data && (
        <InlineError message={t("servers:self_create_quota_failed", { reason: humanizeError(quota.error) })} className="text-xs" />
      )}

      {isAdmin && caps.isDistributed && (
        <RefreshContext.Provider value={cards.scope}>
          <DistributedNodes servers={data?.kind === "fleet" ? data.servers : []} />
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
              <FleetServersCard
                serversCount={servers.length}
                visibleCount={visible.length}
                paged={paged}
                stats={stats}
                phaseFilter={phaseFilter}
                selectedTagItems={selectedTagItems}
                cfg={cfg}
                isAdmin={isAdmin}
                isOwner={isOwner}
                teamMode={teamMode}
                selected={selected}
                selectionDisabled={progress !== null}
                onSelect={select}
                onPhaseFilterChange={(next) => {
                  setPhaseFilter(next);
                  setPage(1);
                }}
                onToggleTag={toggleTag}
                onClearTags={clearTags}
                onResetFilters={() => {
                  setQuery("");
                  setPhaseFilter("all");
                  setTagFilter([]);
                  setPage(1);
                }}
                onReload={reloadAll}
              />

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
