import { useCallback, useMemo, useState } from "react";
import { CheckCircle2, CircleSlash, ClipboardCheck, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MessageLine } from "@/components/MessageLine";
import { Pagination } from "@/components/Pagination";
import { SearchInput } from "@/components/SearchInput";
import { SegmentedControl } from "@/components/SegmentedControl";
import { StatCard } from "@/components/StatCard";
import { EmptyState, ErrorState, Loading } from "@/components/States";
import { Card, CardContent } from "@/components/ui/card";
import { api, errorCode, humanizeError } from "@/lib/api";
import { saveBlob } from "@/lib/download";
import { useAsync, useSearchDebounce, useStepBackOnEmptyPage } from "@/lib/hooks";
import type { Submission, SubmissionStatus } from "@/lib/types";
import { AdminSubmissionRow } from "./submissions/AdminSubmissionRow";
import { ApproveSubmissionDialog } from "./submissions/ApproveSubmissionDialog";
import { RejectSubmissionDialog } from "./submissions/RejectSubmissionDialog";

const PAGE_SIZE = 10;

export function SubmissionsPage() {
  const { t, i18n } = useTranslation("admin");
  const locale = i18n.language;
  const now = Date.now();

  const [selected, setSelected] = useState<Submission | null>(null);
  const [rejectingId, setRejectingId] = useState<string | null>(null);
  const [confirmingDelete, setConfirmingDelete] = useState<string | null>(null);
  const [busy, setBusy] = useState<{ id: string; action: "approve" | "delete" } | null>(null);
  const [downloadingId, setDownloadingId] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  // Session-only map of digests explicitly downloaded by the reviewer in this view.
  const [reviewedDigests, setReviewedDigests] = useState<Record<string, string>>({});

  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | SubmissionStatus>("all");
  const [page, setPage] = useState(1);
  const [expandedId, setExpandedId] = useState<string | null>(null);

  useSearchDebounce(search.trim(), query, (next) => {
    setQuery(next);
    setPage(1);
  });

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
  // A reload may move the submission under approval to another page.
  const approving = selected && (submissions.find((sub) => sub.id === selected.id) ?? selected);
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
  useStepBackOnEmptyPage(!loading && data?.submissions.length === 0 && page > 1, setPage);

  function reviewedDigestOf(sub: Submission): string | undefined {
    return reviewedDigests[sub.id] ?? sub.reviewed_sha256;
  }

  function selectForApproval(sub: Submission | null) {
    setSelected(sub);
    setActionError(null);
  }

  async function approve(id: string, expectedDigest: string) {
    setBusy({ id, action: "approve" });
    setActionError(null);
    try {
      await api.approveSubmission(id, expectedDigest);
      setSelected(null);
    } catch (err) {
      setActionError(humanizeError(err));
      // Discard stale local download digest when a newer upload replaced the context.
      if (errorCode(err) === "context_changed") {
        setReviewedDigests(({ [id]: _stale, ...rest }) => rest);
      }
      if (errorCode(err) === "build_not_started") setSelected(null);
    } finally {
      setBusy(null);
      reload();
    }
  }

  async function reject(reason: string) {
    if (!rejectingId) return;
    try {
      await api.rejectSubmission(rejectingId, reason);
    } finally {
      reload();
    }
  }

  async function remove(id: string) {
    setBusy({ id, action: "delete" });
    setActionError(null);
    try {
      await api.deleteSubmission(id);
      setConfirmingDelete(null);
    } catch (err) {
      setActionError(humanizeError(err));
    } finally {
      setBusy(null);
      reload();
    }
  }

  async function downloadContext(sub: Submission) {
    setActionError(null);
    setDownloadingId(sub.id);
    try {
      const { blob, digest } = await api.downloadSubmissionContext(sub.id);
      saveBlob(blob, `${sub.id}-context.tar.gz`);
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

  function renderList() {
    if (loading && !data) return <div className="py-12"><Loading /></div>;
    if (error) return <div className="py-12"><ErrorState error={error} onRetry={reload} /></div>;
    if (submissions.length === 0) {
      return (
        <div className="p-4">
          <EmptyState
            title={t(filtering ? "search_no_results" : "no_submissions_title")}
            hint={t(filtering ? "search_no_results_hint" : "no_submissions_hint")}
          />
        </div>
      );
    }
    return (
      <>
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
              anyBusy={busy !== null}
              isBusyApprove={busy?.id === sub.id && busy.action === "approve"}
              isBusyDelete={busy?.id === sub.id && busy.action === "delete"}
              anyDownloading={downloadingId !== null}
              isDownloading={downloadingId === sub.id}
              confirmingDelete={confirmingDelete === sub.id}
              reviewedDigest={reviewedDigestOf(sub)}
              onToggleExpand={() => setExpandedId(expandedId === sub.id ? null : sub.id)}
              onOpenApprove={() => selectForApproval(sub)}
              onOpenReject={() => setRejectingId(sub.id)}
              onRequestDelete={() => setConfirmingDelete(sub.id)}
              onConfirmDelete={() => void remove(sub.id)}
              onCancelDelete={() => setConfirmingDelete(null)}
              onDownloadContext={() => void downloadContext(sub)}
            />
          ))}
        </div>

        {matching > PAGE_SIZE && (
          <div className="p-4 border-t">
            <Pagination page={page} pageSize={PAGE_SIZE} total={matching} onChange={setPage} />
          </div>
        )}
      </>
    );
  }

  return (
    <div className="space-y-4">
      {actionError && !approving && <MessageLine kind="error" message={actionError} compact />}

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-4">
        <StatCard icon={ClipboardCheck} label={t("filter_all")} value={stats.total} />
        <StatCard icon={Loader2} label={t("status_pending_review")} value={stats.pending} />
        <StatCard icon={CheckCircle2} label={t("status_approved")} value={stats.approved} />
        <StatCard icon={CircleSlash} label={t("status_rejected")} value={stats.rejected} />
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
          {renderList()}
        </CardContent>
      </Card>

      <ApproveSubmissionDialog
        submission={approving}
        reviewedDigest={approving ? reviewedDigestOf(approving) : undefined}
        locale={locale}
        now={now}
        busy={busy !== null}
        approving={busy?.action === "approve"}
        downloading={approving !== null && downloadingId === approving.id}
        anyDownloading={downloadingId !== null}
        error={actionError}
        onOpenChange={(open) => !open && selectForApproval(null)}
        onDownloadContext={() => approving && void downloadContext(approving)}
        onConfirm={(digest) => approving && void approve(approving.id, digest)}
      />

      <RejectSubmissionDialog
        open={rejectingId !== null}
        onClose={() => setRejectingId(null)}
        onReject={reject}
      />
    </div>
  );
}
