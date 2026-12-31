import { useMemo, useState } from "react";
import { RefreshCw } from "lucide-react";
import { I18nextProvider, useTranslation } from "react-i18next";
import programI18n from "@/i18n/programPages";
import { PageHeader } from "@/components/PageHeader";
import { Pagination } from "@/components/Pagination";
import { CreateProgramDialog } from "@/components/programs/CreateProgramDialog";
import { SearchInput } from "@/components/SearchInput";
import { EmptyState, ErrorState, Loading, RefreshError } from "@/components/States";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import { matchScore } from "@/lib/fuzzy";
import { useAsync, useConfig, usePolling } from "@/lib/hooks";
import type { ServerStatus } from "@/lib/types";
import { cn } from "@/lib/utils";
import { ProgramList } from "./ProgramList";

const REFRESH_MS = 10_000;
const PAGE_SIZE = 20;

const byName = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

function findPrograms(programs: readonly ServerStatus[], query: string): ServerStatus[] {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  return programs
    .filter((p) => terms.length === 0 || matchScore([p.name, p.displayName ?? "", p.image ?? "", ...(p.tags ?? [])], terms) >= 0)
    .sort((a, b) => byName.compare(a.displayName || a.name, b.displayName || b.name));
}

export function ProgramsPage() {
  return (
    <I18nextProvider i18n={programI18n}>
      <ProgramsView />
    </I18nextProvider>
  );
}

function ProgramsView() {
  const { t } = useTranslation(["programs", "ops"]);
  const cfg = useConfig();
  const programs = useAsync(() => api.listPrograms(), [], { coalesce: true });
  usePolling(programs.reload, REFRESH_MS);

  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);
  const found = useMemo(() => findPrograms(programs.data ?? [], query), [programs.data, query]);
  const lastPage = Math.max(1, Math.ceil(found.length / PAGE_SIZE));
  const shownPage = Math.min(page, lastPage);

  // Background polling must not disable the manual refresh button.
  const [refreshing, setRefreshing] = useState(false);
  if (refreshing && !programs.loading) setRefreshing(false);

  function renderList() {
    if (!programs.data) return programs.error ? <ErrorState error={programs.error} onRetry={programs.reload} /> : <Loading />;
    if (programs.data.length === 0) return <EmptyState title={t("empty_title")} hint={t("empty_hint")} />;
    return (
      <>
        {programs.error != null && <RefreshError error={programs.error} />}
        <SearchInput
          value={query}
          onChange={(next) => {
            setQuery(next);
            setPage(1);
          }}
          placeholder={t("search_placeholder")}
          aria-label={t("search_placeholder")}
          className="max-w-md"
        />
        {found.length === 0 ? (
          <EmptyState title={t("search_none", { query: query.trim() })} />
        ) : (
          <ProgramList programs={found.slice((shownPage - 1) * PAGE_SIZE, shownPage * PAGE_SIZE)} onChanged={programs.reload} />
        )}
        {lastPage > 1 && <Pagination page={shownPage} pageSize={PAGE_SIZE} total={found.length} onChange={setPage} />}
      </>
    );
  }

  return (
    <div className="space-y-4">
      <PageHeader
        title={t("title")}
        subtitle={t("subtitle")}
        actions={
          <>
            <Button
              variant="outline"
              size="sm"
              disabled={refreshing}
              aria-label={t("ops:fleet_refresh")}
              title={t("ops:fleet_refresh")}
              onClick={() => {
                setRefreshing(true);
                programs.reload();
              }}
            >
              <RefreshCw className={cn("h-3.5 w-3.5", refreshing && "animate-spin")} />
            </Button>
            {cfg && <CreateProgramDialog cfg={cfg} onOutcomeUnknown={programs.reload} />}
          </>
        }
      />
      {renderList()}
    </div>
  );
}
