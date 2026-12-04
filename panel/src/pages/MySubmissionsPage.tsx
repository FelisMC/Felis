import { useCallback, useEffect, useMemo, useState } from "react";
import { CheckCircle, CircleSlash, ClipboardCheck, Loader2, Plus, Upload } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MessageLine } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { Pagination } from "@/components/Pagination";
import { SearchInput } from "@/components/SearchInput";
import { SegmentedControl } from "@/components/SegmentedControl";
import { StatCard } from "@/components/StatCard";
import { EmptyState, ErrorState, Loading, RefreshError } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { api, humanizeError } from "@/lib/api";
import { useFeatures } from "@/lib/features";
import { STATUS_POLL_FAST_MS, STATUS_POLL_SLOW_MS, useAsync, usePolling } from "@/lib/hooks";
import type { Submission, SubmissionStatus } from "@/lib/types";
import { cn } from "@/lib/utils";
import { MySubmissionRow } from "./submissions/MySubmissionRow";
import { SubmitModpackDialog } from "./submissions/SubmitModpackDialog";
import { PAGE_SIZE, SEARCH_DEBOUNCE_MS } from "./submissions/mySubmissions.utils";

export function MySubmissionsPage() {
  const { t, i18n } = useTranslation("submissions");
  const { features, loaded: featuresLoaded } = useFeatures();
  const submissionsEnabled = !featuresLoaded || (features.customImages && features.allowSubmissions);
  const locale = i18n.language;
  const now = Date.now();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [confirmingWithdraw, setConfirmingWithdraw] = useState<string | null>(null);
  const [withdrawing, setWithdrawing] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | SubmissionStatus>("all");
  const [page, setPage] = useState(1);
  const [expandedId, setExpandedId] = useState<string | null>(null);

  useEffect(() => {
    const next = search.trim();
    if (next === query) return;
    const timer = setTimeout(() => {
      setQuery(next);
      setPage(1);
    }, SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [search, query]);

  const listMine = useCallback(() => {
    if (!submissionsEnabled) return Promise.resolve(null);
    return api.listMySubmissions({
      status: statusFilter === "all" ? undefined : statusFilter,
      query: query || undefined,
      limit: PAGE_SIZE,
      offset: (page - 1) * PAGE_SIZE,
    });
  }, [submissionsEnabled, statusFilter, query, page]);

  const { data, error: fetchError, loading, reload } = useAsync(listMine, [listMine], { keepPrevious: true });
  const submissions = useMemo<Submission[]>(() => data?.submissions ?? [], [data]);
  const matching = data?.total ?? 0;
  const building = submissions.some((s) => s.build_status === "pending" || s.build_status === "building");
  usePolling(reload, building ? STATUS_POLL_FAST_MS : STATUS_POLL_SLOW_MS);

  const stats = useMemo(() => {
    const c = data?.counts ?? { pending_review: 0, approved: 0, rejected: 0 };
    return {
      total: c.pending_review + c.approved + c.rejected,
      pending: c.pending_review,
      approved: c.approved,
      rejected: c.rejected,
    };
  }, [data]);

  const filtering = query !== "" || statusFilter !== "all";
  useEffect(() => {
    if (data && data.submissions.length === 0 && page > 1) {
      setPage(Math.max(1, Math.ceil(data.total / PAGE_SIZE)));
    }
  }, [data, page]);

  async function handleWithdraw(id: string) {
    if (withdrawing) return;
    setWithdrawing(id);
    setActionError(null);
    try {
      await api.withdrawSubmission(id);
      setConfirmingWithdraw(null);
      reload();
    } catch (err) {
      setActionError(humanizeError(err));
    } finally {
      setWithdrawing(null);
    }
  }

  if (!submissionsEnabled) {
    return (
      <div className="space-y-4">
        <PageHeader icon={Upload} title={t("title")} subtitle={t("subtitle")} />
        <Card>
          <CardContent className="space-y-2 p-6 text-sm">
            <p className="font-medium text-foreground">{t("disabled_title")}</p>
            <p className="text-muted-foreground">{t("disabled_desc")}</p>
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <PageHeader
        icon={Upload}
        title={t("title")}
        subtitle={t("subtitle")}
        actions={
          <Button onClick={() => setDialogOpen(true)} size="sm" className="gap-1.5">
            <Plus className="h-4 w-4" />
            {t("submit_card_title")}
          </Button>
        }
        className="mb-6"
      />

      {actionError && <MessageLine kind="error" message={actionError} compact />}
      {!!fetchError && !!data && <RefreshError error={fetchError} />}

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-4">
        <StatCard icon={ClipboardCheck} label={t("filter_all")} value={stats.total} />
        <StatCard
          icon={Loader2}
          label={t("status_pending_review")}
          value={stats.pending}
          accentClass={cn(stats.pending > 0 && "text-amber-500 bg-amber-500/10")}
        />
        <StatCard icon={CheckCircle} label={t("status_approved")} value={stats.approved} accentClass="text-emerald-500 bg-emerald-500/10" />
        <StatCard icon={CircleSlash} label={t("status_rejected")} value={stats.rejected} accentClass="text-rose-500 bg-rose-500/10" />
      </div>

      <Card className="w-full">
        <CardContent className="p-0">
          <div className="flex flex-col sm:flex-row gap-3 p-4 border-b">
            <SearchInput value={search} onChange={setSearch} placeholder={t("search_placeholder")} />
            <SegmentedControl
              label={t("table_status")}
              value={statusFilter}
              onChange={(key) => {
                setStatusFilter(key);
                setPage(1);
              }}
              segments={[
                { key: "all", label: t("filter_all"), count: stats.total },
                { key: "pending_review", label: t("status_pending_review"), count: stats.pending },
                { key: "approved", label: t("status_approved"), count: stats.approved },
                { key: "rejected", label: t("status_rejected"), count: stats.rejected },
              ]}
            />
          </div>

          {(() => {
            if (loading && !data) {
              return <div className="py-12"><Loading /></div>;
            }
            if (fetchError && !data) {
              return <div className="py-12"><ErrorState error={fetchError} onRetry={reload} /></div>;
            }
            if (submissions.length === 0) {
              return (
                <div className="p-4 border-b-0">
                  <EmptyState
                    title={filtering ? t("search_no_results") : t("no_submissions_title")}
                    hint={filtering ? t("search_no_results_hint") : t("no_submissions_hint")}
                  />
                </div>
              );
            }
            return (
              <div className="w-full">
                <div className="hidden md:grid grid-cols-12 gap-3 px-4 py-2.5 text-[11px] font-semibold text-muted-foreground border-b select-none">
                  <div className="col-span-6">{t("table_display_name")}</div>
                  <div className="col-span-3 text-center">{t("table_status")}</div>
                  <div className="col-span-3">{t("table_created_at")}</div>
                </div>

                <div className="divide-y divide-border/60">
                  {submissions.map((sub) => (
                    <MySubmissionRow
                      key={sub.id}
                      sub={sub}
                      locale={locale}
                      now={now}
                      isExpanded={expandedId === sub.id}
                      onToggleExpand={() => setExpandedId(expandedId === sub.id ? null : sub.id)}
                      confirmingWithdraw={confirmingWithdraw === sub.id}
                      withdrawing={withdrawing === sub.id}
                      anyWithdrawing={withdrawing !== null}
                      onRequestWithdraw={() => setConfirmingWithdraw(sub.id)}
                      onCancelWithdraw={() => setConfirmingWithdraw(null)}
                      onConfirmWithdraw={() => void handleWithdraw(sub.id)}
                    />
                  ))}
                </div>

                {matching > PAGE_SIZE && (
                  <div className="p-4 border-t">
                    <Pagination page={page} total={matching} pageSize={PAGE_SIZE} onChange={setPage} />
                  </div>
                )}
              </div>
            );
          })()}
        </CardContent>
      </Card>

      <SubmitModpackDialog open={dialogOpen} onOpenChange={setDialogOpen} onSubmitted={reload} />
    </div>
  );
}
