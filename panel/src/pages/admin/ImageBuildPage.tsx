import { useCallback, useEffect, useMemo, useState } from "react";
import { Cpu } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { PageHeader, PageHeaderActionPortal } from "@/components/PageHeader";
import { Pagination } from "@/components/Pagination";
import { SearchInput } from "@/components/SearchInput";
import { EmptyState, ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { api, buildLogsStreamURL, humanizeError } from "@/lib/api";
import { useAsync, useConfig } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import type { Build } from "@/lib/types";
import { cn } from "@/lib/utils";
import { ImageBuildRow } from "./image-build/ImageBuildRow";
import { TriggerBuildDialog } from "./image-build/TriggerBuildDialog";
import { isActive, PAGE_SIZE, POLL_MS, SEARCH_DEBOUNCE_MS, serverQuery } from "./image-build/imageBuild.utils";

export function ImageBuildPage({
  embedded = false,
  actionsHost,
}: { embedded?: boolean; actionsHost?: HTMLElement | null } = {}) {
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const now = Date.now();
  const config = useConfig();
  const { isOwner, identity } = useTier();

  const [activeLogBuildId, setActiveLogBuildId] = useState<string | null>(null);
  const [cancelBuild, setCancelBuild] = useState<Build | null>(null);
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);

  useEffect(() => {
    const next = serverQuery(search, t);
    if (next === query) return;
    const timer = setTimeout(() => {
      setQuery(next);
      setPage(1);
    }, SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [search, t, query]);

  const listBuilds = useCallback(
    () => api.listBuilds({ query: query || undefined, limit: PAGE_SIZE, offset: (page - 1) * PAGE_SIZE }),
    [query, page],
  );
  const {
    data: buildPage,
    error: listError,
    loading: loadingBuilds,
    reload: reloadBuilds,
  } = useAsync(listBuilds, [listBuilds], { keepPrevious: true });
  const builds = useMemo(() => buildPage?.builds ?? [], [buildPage]);
  const total = buildPage?.total ?? 0;

  useEffect(() => {
    if (!builds.some(isActive)) return;
    const timer = setInterval(reloadBuilds, POLL_MS);
    return () => clearInterval(timer);
  }, [builds, reloadBuilds]);

  async function handleCancel(id: string) {
    await api.cancelBuild(id);
    reloadBuilds();
  }

  if (!config) {
    return <Loading label={t("common:loading_config")} />;
  }

  const triggerDialog = (
    <TriggerBuildDialog
      isOwner={isOwner}
      onTriggered={(newBuildId) => {
        setSearch("");
        setQuery("");
        setPage(1);
        reloadBuilds();
        setActiveLogBuildId(newBuildId);
      }}
    />
  );

  return (
    <div className="space-y-4">
      {embedded ? (
        <PageHeaderActionPortal host={actionsHost}>{triggerDialog}</PageHeaderActionPortal>
      ) : (
        <PageHeader icon={Cpu} title={t("builds_title")} subtitle={t("builds_subtitle")} actions={triggerDialog} className="mb-6" />
      )}

      <Card className="w-full">
        <CardContent className="p-0">
          <div className="p-4 border-b">
            <SearchInput value={search} onChange={setSearch} placeholder={t("builds_search_placeholder")} />
          </div>

          {(() => {
            if (buildPage === null && listError) {
              return <ErrorState error={listError} onRetry={reloadBuilds} />;
            }
            if (buildPage === null && loadingBuilds) {
              return <div className="py-12"><Loading /></div>;
            }
            if (builds.length === 0) {
              return (
                <div className="p-4">
                  <EmptyState
                    title={query ? t("search_no_results") : t("no_builds_title")}
                    hint={query ? t("search_no_results_hint") : t("no_builds_hint")}
                  />
                </div>
              );
            }
            return (
              <div className="w-full">
                {listError !== null && (
                  <div className="flex flex-wrap items-center gap-2 px-4 pt-3">
                    <MessageLine
                      kind="error"
                      message={t("builds_refresh_failed", { reason: humanizeError(listError) })}
                      className="flex-1"
                    />
                    <Button variant="outline" size="sm" onClick={reloadBuilds}>
                      {t("common:try_again")}
                    </Button>
                  </div>
                )}
                <div
                  className={cn(
                    "hidden md:grid grid-cols-[minmax(0,1fr)_6rem_minmax(0,11rem)_5.5rem_5.5rem_10.5rem] gap-4",
                    "px-4 py-2.5 text-[11px] font-semibold text-muted-foreground border-b select-none",
                  )}
                >
                  <div>{t("table_ref")}</div>
                  <div className="text-center">{t("table_status")}</div>
                  <div>{t("table_requester")}</div>
                  <div className="text-center">{t("table_created_at")}</div>
                  <div className="text-center">{t("table_duration")}</div>
                  <div className="text-right">{t("table_action")}</div>
                </div>
                <ul className="divide-y divide-border">
                  {builds.map((b) => (
                    <ImageBuildRow
                      key={b.id}
                      build={b}
                      locale={locale}
                      now={now}
                      isOwnBuild={identity?.email === b.requested_by}
                      logsOpen={activeLogBuildId === b.id}
                      logsUrl={buildLogsStreamURL(config.apiBase, b.id)}
                      onToggleLogs={() => setActiveLogBuildId(activeLogBuildId === b.id ? null : b.id)}
                      onCancel={() => setCancelBuild(b)}
                    />
                  ))}
                </ul>

                {total > PAGE_SIZE && (
                  <div className="p-4 border-t">
                    <Pagination page={page} pageSize={PAGE_SIZE} total={total} onChange={setPage} />
                  </div>
                )}
              </div>
            );
          })()}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={cancelBuild !== null}
        onOpenChange={(o) => !o && setCancelBuild(null)}
        title={t("cancel_build_title")}
        description={
          <>
            {t("cancel_build_desc")}{" "}
            <code className="break-all font-mono text-foreground">{cancelBuild?.image_ref}</code>
          </>
        }
        cancelLabel={t("cancel_build_keep")}
        confirmLabel={t("cancel_build_confirm")}
        onConfirm={() => handleCancel(cancelBuild!.id)}
      />
    </div>
  );
}
