import { useEffect, useMemo, useRef, useState } from "react";
import { RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { NavigationType, useNavigationType, useSearchParams } from "react-router";
import { Button } from "@/components/ui/button";
import { SearchInput } from "@/components/SearchInput";
import { Select, SelectTrigger, SelectValue, SelectContent, SelectItem } from "@/components/ui/select";
import { PHASE_KEY } from "@/components/phase.utils";
import { Loading, ErrorState, EmptyState, RefreshError } from "@/components/States";
import { Pagination } from "@/components/Pagination";
import { useToast } from "@/components/Toaster";
import { DistributedNodes } from "@/components/DistributedNodes";
import { AdminConsoleNotice } from "@/components/AdminConsole";
import { CreateBlockedNote } from "@/components/create-server/CreateBlockedNote";
import { createBlock } from "@/components/create-server/createAccess.utils";
import { CreateServerDialog } from "@/components/CreateServerDialog";
import { InlineError } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { TagFilterPopover } from "@/components/TagFilterPopover";
import { api, humanizeError } from "@/lib/api";
import { RefreshContext, useAsync, useConfig, usePageRefresh, usePolling, useSearchDebounce } from "@/lib/hooks";
import { useCapabilities } from "@/lib/features";
import { saveServerListView } from "@/lib/serverListView";
import { useTier } from "@/lib/tier";
import type { Phase } from "@/lib/types";
import { cn } from "@/lib/utils";
import {
  changeListView,
  collectAvailableTags,
  computeFleetStats,
  filterAndSortServers,
  ownedNames,
  PAGE_SIZE_KEY,
  PAGE_SIZES,
  PHASES,
  readListView,
  savedPageSize,
  selectable,
  SORT_KEYS,
  SORT_LABEL,
  toUnifiedServers,
  type ListView,
  type ServerList,
  type SortKey,
  type UnifiedServer,
} from "./servers.utils";
import { BatchBar, type BatchKind, type BatchOutcome, type BatchProgress } from "./BatchBar";
import { FleetServersCard } from "./FleetServersCard";

const REFRESH_MS = 10_000;

export function ServersPage() {
  const { t } = useTranslation(["ops", "servers"]);
  const { identity, isAdmin, isOwner } = useTier();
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
  const blocked = isAdmin || identity?.admin_url ? null : createBlock(caps.loaded, teamMode, quota.data);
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

  const [params, setParams] = useSearchParams();
  const view = useMemo(() => readListView(params), [params]);
  const changeView = (change: Partial<ListView>) => setParams((current) => changeListView(current, change), { replace: true });
  useEffect(() => saveServerListView(params), [params]);

  const [query, setQuery] = useState(view.query);
  useSearchDebounce(query, view.query, (next) => changeView({ query: next }));
  const navigation = useNavigationType();
  // Typing replaces the address; the menu and the browser buttons change it from outside the search box.
  useEffect(() => {
    if (navigation !== NavigationType.Replace) setQuery(view.query);
  }, [navigation, view.query]);

  const [pageSize, setPageSize] = useState(savedPageSize);
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
  const [progress, setProgress] = useState<BatchProgress | null>(null);
  const [outcomes, setOutcomes] = useState<BatchOutcome[] | null>(null);

  function changePageSize(next: number) {
    setPageSize(next);
    changeView({});
    try {
      window.localStorage.setItem(PAGE_SIZE_KEY, String(next));
    } catch {
      // Keep the choice for this visit when browser storage is unavailable.
    }
  }

  function toggleTag(key: string) {
    changeView({ tags: view.tags.includes(key) ? view.tags.filter((k) => k !== key) : [...view.tags, key] });
  }

  function clearTags() {
    changeView({ tags: [] });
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
    () => view.tags.filter((key) => availableTags.some((tag) => tag.key === key)),
    [view.tags, availableTags],
  );
  const selectedTagItems = useMemo(
    () => availableTags.filter((tag) => activeTags.includes(tag.key)),
    [availableTags, activeTags],
  );

  const stats = useMemo(() => computeFleetStats(servers), [servers]);

  const systemCount = useMemo(() => servers.filter((s) => s.system).length, [servers]);

  const rootDomain = cfg?.rootDomain ?? "";
  const visible = useMemo(
    () => filterAndSortServers(servers, query, rootDomain, view.phase, activeTags, view.sort),
    [servers, query, rootDomain, view.phase, activeTags, view.sort],
  );

  const totalPages = Math.max(1, Math.ceil(visible.length / pageSize));
  const safePage = query === view.query ? Math.min(view.page, totalPages) : 1;
  const paged = visible.slice((safePage - 1) * pageSize, safePage * pageSize);

  // Only servers the current filters show count as selected, so a batch never reaches a hidden one.
  const picked = useMemo(
    () => visible.filter((s) => selected.has(s.name) && selectable(s, isAdmin)),
    [visible, selected, isAdmin],
  );

  async function runBatch(kind: BatchKind, targets: UnifiedServer[], notice = false) {
    setOutcomes(null);
    const done: BatchOutcome[] = [];
    for (const [i, s] of targets.entries()) {
      const label = s.displayName || s.name;
      setProgress({ current: i + 1, total: targets.length, label });
      try {
        await (kind === "restart" ? api.restart(s.name, notice) : api[kind](s.name));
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

  const quotaUnread = quota.loading && !quota.data;
  let empty: { title: string; hint?: string } = {
    title: "servers:no_servers_linked",
    hint: teamMode ? "servers:no_servers_team_hint" : "servers:no_servers_hint",
  };
  if (isAdmin) empty = { title: "fleet_empty_title", hint: "fleet_empty_hint" };
  else if (selfCreate?.canCreate) empty = { title: "servers:no_servers_create_title", hint: "servers:no_servers_create_hint" };
  else if (quotaUnread || identity?.admin_url) empty = { title: "servers:no_servers_linked" };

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

      <AdminConsoleNotice />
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
              onChange={setQuery}
              placeholder={isAdmin ? t("fleet_search_placeholder") : t("servers:search_placeholder")}
            />
            <Select value={view.phase} onValueChange={(v) => changeView({ phase: v as Phase | "all" })}>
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
            <Select value={view.sort} onValueChange={(v) => changeView({ sort: v as SortKey })}>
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
                onRun={(kind, notice) => void runBatch(kind, picked, notice)}
                onClear={() => setSelected(new Set())}
                onDismiss={() => setOutcomes(null)}
              />
            </div>
          )}

          {servers.length === 0 ? (
            <EmptyState title={t(empty.title)} hint={empty.hint && t(empty.hint)} />
          ) : (
            <>
              {isAdmin && systemCount === servers.length && (
                <EmptyState title={t("fleet_system_only_title")} hint={t("fleet_system_only_hint")} />
              )}
              <FleetServersCard
                serversCount={servers.length}
                systemCount={systemCount}
                visibleCount={visible.length}
                paged={paged}
                stats={stats}
                phaseFilter={view.phase}
                selectedTagItems={selectedTagItems}
                cfg={cfg}
                isAdmin={isAdmin}
                isOwner={isOwner}
                teamMode={teamMode}
                selected={selected}
                selectionDisabled={progress !== null}
                onSelect={select}
                onPhaseFilterChange={(phase) => changeView({ phase })}
                onToggleTag={toggleTag}
                onClearTags={clearTags}
                onResetFilters={() => {
                  setQuery("");
                  changeView({ query: "", phase: "all", tags: [] });
                }}
                onReload={reloadAll}
              />

              {totalPages > 1 && (
                <Pagination
                  page={safePage}
                  pageSize={pageSize}
                  total={visible.length}
                  onChange={(page) => changeView({ page })}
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
