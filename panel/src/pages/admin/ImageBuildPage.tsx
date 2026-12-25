import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { PageHeaderActionPortal } from "@/components/PageHeader";
import { Pagination } from "@/components/Pagination";
import { SearchInput } from "@/components/SearchInput";
import { EmptyState, ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { api, buildLogsStreamURL, humanizeError } from "@/lib/api";
import { useAsync, useConfig, usePolling, useSearchDebounce } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import type { Build } from "@/lib/types";
import { cn } from "@/lib/utils";
import { ImageBuildRow } from "./image-build/ImageBuildRow";
import { TriggerBuildDialog } from "./image-build/TriggerBuildDialog";
import { BUILD_ROW_GRID, isActive, PAGE_SIZE, POLL_MS, requestedBy, serverQuery } from "./image-build/imageBuild.utils";

export function ImageBuildPage({ actionsHost }: { actionsHost: HTMLElement | null }) {
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const now = Date.now();
  const config = useConfig();
  const { isOwner, identity } = useTier();

  const [activeLogBuildId, setActiveLogBuildId] = useState<string | null>(null);
  const [cancelling, setCancelling] = useState<Build | null>(null);
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);

  useSearchDebounce(serverQuery(search, t), query, (next) => {
    setQuery(next);
    setPage(1);
  });

  const listBuilds = useCallback(
    () => api.listBuilds({ query: query || undefined, limit: PAGE_SIZE, offset: (page - 1) * PAGE_SIZE }),
    [query, page],
  );
  const { data, error, reload } = useAsync(listBuilds, [listBuilds], { keepPrevious: true, coalesce: true });
  const builds = useMemo(() => data?.builds ?? [], [data]);

  usePolling(reload, builds.some(isActive) ? POLL_MS : null);

  if (!config) return <Loading label={t("common:loading_config")} />;
  const { apiBase } = config;

  async function cancelBuild() {
    if (!cancelling) return;
    await api.cancelBuild(cancelling.id);
    reload();
  }

  function onTriggered(buildId: string) {
    setSearch("");
    setQuery("");
    setPage(1);
    reload();
    setActiveLogBuildId(buildId);
  }

  function renderList() {
    if (!data) return error ? <ErrorState error={error} onRetry={reload} /> : <div className="py-12"><Loading /></div>;
    if (builds.length === 0) {
      return (
        <div className="p-4">
          <EmptyState
            title={t(query ? "search_no_results" : "no_builds_title")}
            hint={t(query ? "search_no_results_hint" : "no_builds_hint")}
          />
        </div>
      );
    }
    return (
      <>
        {error !== null && (
          <div className="flex flex-wrap items-center gap-2 px-4 pt-3">
            <MessageLine
              kind="error"
              message={t("builds_refresh_failed", { reason: humanizeError(error) })}
              className="flex-1"
            />
            <Button variant="outline" size="sm" onClick={reload}>
              {t("common:try_again")}
            </Button>
          </div>
        )}
        <div
          className={cn(
            "hidden px-4 py-2.5 text-[11px] font-semibold text-muted-foreground border-b select-none",
            BUILD_ROW_GRID,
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
          {builds.map((build) => (
            <ImageBuildRow
              key={build.id}
              build={build}
              locale={locale}
              now={now}
              isOwnBuild={requestedBy(build, identity)}
              logsOpen={activeLogBuildId === build.id}
              logsUrl={buildLogsStreamURL(apiBase, build.id)}
              onToggleLogs={() => setActiveLogBuildId(activeLogBuildId === build.id ? null : build.id)}
              onCancel={() => setCancelling(build)}
            />
          ))}
        </ul>
        {data.total > PAGE_SIZE && (
          <div className="p-4 border-t">
            <Pagination page={page} pageSize={PAGE_SIZE} total={data.total} onChange={setPage} />
          </div>
        )}
      </>
    );
  }

  return (
    <div className="space-y-4">
      <PageHeaderActionPortal host={actionsHost}>
        <TriggerBuildDialog isOwner={isOwner} onTriggered={onTriggered} />
      </PageHeaderActionPortal>

      <Card className="w-full">
        <CardContent className="p-0">
          <div className="p-4 border-b">
            <SearchInput value={search} onChange={setSearch} placeholder={t("builds_search_placeholder")} />
          </div>
          {renderList()}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={cancelling !== null}
        onOpenChange={(open) => !open && setCancelling(null)}
        title={t("cancel_build_title")}
        description={
          <>
            {t("cancel_build_desc")}{" "}
            <code className="break-all font-mono text-foreground">{cancelling?.image_ref}</code>
          </>
        }
        cancelLabel={t("cancel_build_keep")}
        confirmLabel={t("cancel_build_confirm")}
        onConfirm={cancelBuild}
      />
    </div>
  );
}
