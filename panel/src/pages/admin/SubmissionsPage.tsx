import { useCallback, useEffect, useMemo, useState } from "react";
import { CheckCircle2, CircleSlash, ClipboardCheck, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent } from "@/components/ui/card";
import { StatCard } from "@/components/StatCard";
import { PageHeader } from "@/components/PageHeader";
import { SearchInput } from "@/components/SearchInput";
import { SegmentedControl } from "@/components/SegmentedControl";
import { cn } from "@/lib/utils";
import { MessageLine } from "@/components/MessageLine";
import { Loading, ErrorState, EmptyState } from "@/components/States";
import { Pagination } from "@/components/Pagination";
import { api, humanizeError } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import type { ApiError, Submission, SubmissionStatus } from "@/lib/types";
import { AdminSubmissionRow } from "./submissions/AdminSubmissionRow";
import { ApproveSubmissionDialog } from "./submissions/ApproveSubmissionDialog";
import { RejectSubmissionDialog } from "./submissions/RejectSubmissionDialog";

const PAGE_SIZE = 10;
const SEARCH_DEBOUNCE_MS = 300;

export function SubmissionsPage({ embedded = false }: { embedded?: boolean } = {}) {
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const now = Date.now();

  const [approvingId, setApprovingId] = useState<string | null>(null);
  const [approvingFallback, setApprovingFallback] = useState<Submission | null>(null);
  const [manualDigest, setManualDigest] = useState("");
  const [rejectDialogOpen, setRejectDialogOpen] = useState(false);
  const [rejectingId, setRejectingId] = useState<string | null>(null);
  const [rejectReason, setRejectReason] = useState("");
  const [actionError, setActionError] = useState<string | null>(null);

  const [busyId, setBusyId] = useState<string | null>(null);
  const [busyType, setBusyType] = useState<"approve" | "reject" | "delete" | null>(null);
  const [downloadingId, setDownloadingId] = useState<string | null>(null);
  // Session-only map of digests explicitly downloaded by the reviewer in this view.
  const [reviewedDigests, setReviewedDigests] = useState<Record<string, string>>({});
  // Delete arms the row before firing because deletion also reclaims uploaded build context.
  const [confirmingDelete, setConfirmingDelete] = useState<string | null>(null);

  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | SubmissionStatus>("all");
  const [page, setPage] = useState(1);
  const [expandedId, setExpandedId] = useState<string | null>(null);

  // Skip debouncing when the search term matches what is already active so paging is preserved.
  useEffect(() => {
    const next = search.trim();
    if (next === query) return;
    const timer = setTimeout(() => {
      setQuery(next);
      setPage(1);
    }, SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [search, query]);

  const listSubmissions = useCallback(
    () =>
      api.listSubmissions({
        status: statusFilter === "all" ? undefined : statusFilter,
        query: query || undefined,
        limit: PAGE_SIZE,
        offset: (page - 1) * PAGE_SIZE,
      }),
    [statusFilter, query, page],
  );
  const { data, error, loading, reload } = useAsync(listSubmissions, [listSubmissions], { keepPrevious: true });
  const submissions = useMemo<Submission[]>(() => data?.submissions ?? [], [data]);
  const approvingSub = useMemo(() => {
    if (!approvingId) return null;
    return submissions.find((s) => s.id === approvingId) ?? approvingFallback;
  }, [approvingId, approvingFallback, submissions]);
  const matching = data?.total ?? 0;

  // Stat cards and filter counts always reflect the full queue regardless of active filter.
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

  // Step back when a review or delete empties the last page.
  useEffect(() => {
    if (data && data.submissions.length === 0 && page > 1) setPage(Math.max(1, Math.ceil(data.total / PAGE_SIZE)));
  }, [data, page]);

  function reviewedDigestOf(sub: Submission): string | undefined {
    return reviewedDigests[sub.id] ?? sub.reviewed_sha256;
  }

  function openApproveDialog(sub: Submission) {
    setApprovingId(sub.id);
    setApprovingFallback(sub);
    setManualDigest("");
    setActionError(null);
  }

  async function handleApproveConfirm(expectedDigest: string) {
    if (!approvingSub || busyId || !expectedDigest) return;
    setBusyId(approvingSub.id);
    setBusyType("approve");
    setActionError(null);
    try {
      await api.approveSubmission(approvingSub.id, expectedDigest);
      setApprovingId(null);
      setApprovingFallback(null);
      setManualDigest("");
      reload();
    } catch (err) {
      setActionError(humanizeError(err));
      // Discard stale local download digest when a newer upload replaced the context.
      if ((err as Partial<ApiError>).code === "context_changed") {
        setReviewedDigests(({ [approvingSub.id]: _stale, ...rest }) => rest);
        reload();
      }
    } finally {
      setBusyId(null);
      setBusyType(null);
    }
  }

  function openRejectDialog(id: string) {
    setRejectingId(id);
    setRejectReason("");
    setActionError(null);
    setRejectDialogOpen(true);
  }

  async function handleDelete(id: string) {
    if (busyId) return;
    setBusyId(id);
    setBusyType("delete");
    setActionError(null);
    try {
      await api.deleteSubmission(id);
      setConfirmingDelete(null);
      reload();
    } catch (err) {
      setActionError(humanizeError(err));
    } finally {
      setBusyId(null);
      setBusyType(null);
    }
  }

  async function handleRejectSubmit(e?: React.FormEvent) {
    e?.preventDefault();
    if (!rejectingId || !rejectReason.trim()) return;
    setBusyId(rejectingId);
    setBusyType("reject");
    setActionError(null);
    try {
      await api.rejectSubmission(rejectingId, rejectReason.trim());
      setRejectDialogOpen(false);
      reload();
    } catch (err) {
      setActionError(humanizeError(err));
    } finally {
      setBusyId(null);
      setBusyType(null);
    }
  }

  async function handleDownloadContext(sub: Submission) {
    setActionError(null);
    setDownloadingId(sub.id);
    try {
      const digest = await api.downloadSubmissionContext(sub.id);
      if (digest) {
        setReviewedDigests((prev) => ({ ...prev, [sub.id]: digest }));
        if (digest !== sub.context_sha256) reload();
      }
    } catch (err) {
      setActionError(humanizeError(err));
    } finally {
      setDownloadingId(null);
    }
  }

  return (
    <div className="space-y-4">
      {!embedded && (
        <PageHeader icon={ClipboardCheck} title={t("submissions_title")} subtitle={t("submissions_subtitle")} />
      )}

      {actionError && <MessageLine kind="error" message={actionError} compact />}

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-4">
        <StatCard icon={ClipboardCheck} label={t("filter_all")} value={stats.total} />
        <StatCard
          icon={Loader2}
          label={t("status_pending_review")}
          value={stats.pending}
          accentClass={cn(stats.pending > 0 && "text-amber-500 bg-amber-500/10")}
        />
        <StatCard
          icon={CheckCircle2}
          label={t("status_approved")}
          value={stats.approved}
          accentClass="text-emerald-500 bg-emerald-500/10"
        />
        <StatCard
          icon={CircleSlash}
          label={t("status_rejected")}
          value={stats.rejected}
          accentClass="text-rose-500 bg-rose-500/10"
        />
      </div>

      <Card className="w-full">
        <CardContent className="p-0">
          <div className="flex flex-col sm:flex-row gap-3 p-4 border-b">
            <SearchInput value={search} onChange={setSearch} placeholder={t("submissions_search_placeholder")} />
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
            if (loading && !data) return <div className="py-12"><Loading /></div>;
            if (error) return <div className="py-12"><ErrorState error={error} onRetry={reload} /></div>;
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
                  <div className="col-span-4">{t("table_display_name")}</div>
                  <div className="col-span-3">{t("table_submitted_by")}</div>
                  <div className="col-span-2 text-center">{t("table_status")}</div>
                  <div className="col-span-2">{t("table_created_at")}</div>
                  <div className="col-span-1 text-right">{t("table_action")}</div>
                </div>

                <div className="divide-y divide-border select-text">
                  {submissions.map((sub) => (
                    <AdminSubmissionRow
                      key={sub.id}
                      sub={sub}
                      locale={locale}
                      now={now}
                      isExpanded={expandedId === sub.id}
                      anyBusy={!!busyId}
                      isBusyApprove={busyId === sub.id && busyType === "approve"}
                      isBusyReject={busyId === sub.id && busyType === "reject"}
                      isBusyDelete={busyId === sub.id && busyType === "delete"}
                      anyDownloading={!!downloadingId}
                      isDownloading={downloadingId === sub.id}
                      confirmingDelete={confirmingDelete === sub.id}
                      reviewedDigest={reviewedDigestOf(sub)}
                      onToggleExpand={() => setExpandedId(expandedId === sub.id ? null : sub.id)}
                      onOpenApprove={() => openApproveDialog(sub)}
                      onOpenReject={() => openRejectDialog(sub.id)}
                      onRequestDelete={() => setConfirmingDelete(sub.id)}
                      onConfirmDelete={() => handleDelete(sub.id)}
                      onCancelDelete={() => setConfirmingDelete(null)}
                      onDownloadContext={() => handleDownloadContext(sub)}
                    />
                  ))}
                </div>

                {matching > PAGE_SIZE && (
                  <div className="p-4 border-t">
                    <Pagination page={page} pageSize={PAGE_SIZE} total={matching} onChange={setPage} />
                  </div>
                )}
              </div>
            );
          })()}
        </CardContent>
      </Card>

      <ApproveSubmissionDialog
        submission={approvingSub}
        reviewedDigest={approvingSub ? reviewedDigestOf(approvingSub) : undefined}
        manualDigest={manualDigest}
        locale={locale}
        now={now}
        busy={!!busyId}
        approving={!!busyId && busyType === "approve"}
        downloading={approvingSub ? downloadingId === approvingSub.id : false}
        anyDownloading={!!downloadingId}
        error={approvingSub ? actionError : null}
        onOpenChange={(o) => {
          if (!o) {
            setApprovingId(null);
            setApprovingFallback(null);
            setManualDigest("");
            setActionError(null);
          }
        }}
        onManualDigestChange={setManualDigest}
        onDownloadContext={() => {
          if (approvingSub) void handleDownloadContext(approvingSub);
        }}
        onConfirm={(digest) => void handleApproveConfirm(digest)}
      />

      <RejectSubmissionDialog
        open={rejectDialogOpen}
        reason={rejectReason}
        busy={!!busyId}
        rejecting={!!busyId && busyType === "reject"}
        onOpenChange={(o) => {
          setRejectDialogOpen(o);
          if (!o) {
            setRejectingId(null);
            setRejectReason("");
            setActionError(null);
          }
        }}
        onReasonChange={setRejectReason}
        onSubmit={handleRejectSubmit}
      />
    </div>
  );
}
