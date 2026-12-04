import {
  Check,
  ChevronDown,
  ChevronUp,
  Download,
  Loader2,
  ShieldCheck,
  Trash2,
  TriangleAlert,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { InlineConfirm } from "@/components/InlineConfirm";
import { SubmissionStatusBadge } from "@/components/SubmissionStatusBadge";
import { Button } from "@/components/ui/button";
import { formatAbsolute, formatRelative } from "@/lib/format";
import type { Submission } from "@/lib/types";
import { cn } from "@/lib/utils";

interface AdminSubmissionRowProps {
  sub: Submission;
  locale: string;
  now: number;
  isExpanded: boolean;
  anyBusy: boolean;
  isBusyApprove: boolean;
  isBusyReject: boolean;
  isBusyDelete: boolean;
  anyDownloading: boolean;
  isDownloading: boolean;
  confirmingDelete: boolean;
  reviewedDigest?: string;
  onToggleExpand: () => void;
  onOpenApprove: () => void;
  onOpenReject: () => void;
  onRequestDelete: () => void;
  onConfirmDelete: () => void;
  onCancelDelete: () => void;
  onDownloadContext: () => void;
}

export function AdminSubmissionRow({
  sub,
  locale,
  now,
  isExpanded,
  anyBusy,
  isBusyApprove,
  isBusyReject,
  isBusyDelete,
  anyDownloading,
  isDownloading,
  confirmingDelete,
  reviewedDigest,
  onToggleExpand,
  onOpenApprove,
  onOpenReject,
  onRequestDelete,
  onConfirmDelete,
  onCancelDelete,
  onDownloadContext,
}: AdminSubmissionRowProps) {
  const { t } = useTranslation("admin");
  const isStale = Boolean(reviewedDigest && sub.context_sha256 && reviewedDigest !== sub.context_sha256);
  const approveDisabled = anyBusy || !sub.context_sha256 || isStale;
  let approveTitle = t("approve_btn");
  if (!sub.context_sha256) {
    approveTitle = t("approve_needs_context");
  } else if (isStale) {
    approveTitle = t("context_sha256_stale", { digest: (reviewedDigest ?? "").slice(0, 12) });
  }

  return (
    <div className="flex flex-col">
      <div
        className={cn(
          "grid grid-cols-1 md:grid-cols-12 gap-3 items-center px-4 py-3 text-xs transition-colors hover:bg-accent/25 cursor-pointer",
          isExpanded && "bg-muted/10",
        )}
        onClick={onToggleExpand}
      >
        <div className="col-span-4 flex items-center gap-2 min-w-0">
          {isExpanded ? (
            <ChevronUp className="h-4 w-4 shrink-0 text-muted-foreground/60" />
          ) : (
            <ChevronDown className="h-4 w-4 shrink-0 text-muted-foreground/60" />
          )}
          <span className="font-semibold truncate">{sub.display_name}</span>
          <span className="text-[10px] text-muted-foreground font-mono bg-muted/40 px-1 py-0.2 rounded shrink-0">
            {sub.id}
          </span>
        </div>

        <div className="col-span-3 truncate text-muted-foreground" title={sub.submitted_by}>
          {sub.submitted_by}
        </div>

        <div className="col-span-2 md:text-center py-0.5">
          <SubmissionStatusBadge status={sub.status} />
        </div>

        <div className="col-span-2 text-muted-foreground" title={formatAbsolute(sub.created_at, locale)}>
          {formatRelative(sub.created_at, now, locale)}
        </div>

        {/* Two-step delete reclaims the uploaded context from the uploads PVC. */}
        <div className="col-span-1 text-right" onClick={(e) => e.stopPropagation()}>
          <div className="flex items-center justify-end gap-1.5">
            {sub.status === "pending_review" && (
              <>
                <Button
                  size="icon"
                  variant="outline"
                  className={cn(
                    "h-7 w-7 text-emerald-500 hover:text-emerald-600",
                    "border-emerald-500/20 hover:bg-emerald-500/10 focus-visible:ring-emerald-500",
                  )}
                  onClick={onOpenApprove}
                  disabled={approveDisabled}
                  aria-label={t("approve_btn")}
                  title={approveTitle}
                >
                  {isBusyApprove ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
                </Button>
                <Button
                  size="icon"
                  variant="outline"
                  className={cn(
                    "h-7 w-7 text-rose-500 hover:text-rose-600",
                    "border-rose-500/20 hover:bg-rose-500/10 focus-visible:ring-rose-500",
                  )}
                  onClick={onOpenReject}
                  disabled={anyBusy}
                  aria-label={t("reject_btn")}
                  title={t("reject_btn")}
                >
                  {isBusyReject ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <X className="h-3.5 w-3.5" />}
                </Button>
              </>
            )}
            {confirmingDelete ? (
              <InlineConfirm
                open={true}
                confirming={isBusyDelete}
                onConfirm={onConfirmDelete}
                onCancel={onCancelDelete}
                confirmLabel={t("delete_submission_confirm")}
                cancelLabel={t("delete_submission_cancel")}
                className="flex shrink-0 items-center gap-1"
              />
            ) : (
              <Button
                size="icon"
                variant="outline"
                className={cn(
                  "h-7 w-7 text-destructive hover:text-destructive",
                  "border-destructive/20 hover:bg-destructive/10 focus-visible:ring-destructive",
                )}
                onClick={onRequestDelete}
                disabled={anyBusy}
                aria-label={t("delete_submission_btn")}
                title={t("delete_submission_btn")}
              >
                {isBusyDelete ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
              </Button>
            )}
          </div>
        </div>
      </div>

      {isExpanded && (
        <div className="px-10 py-3 bg-muted/20 border-t border-b border-border/40 text-xs text-muted-foreground space-y-2">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <div>
              <p className="font-semibold text-foreground mb-1">{t("context_ref_label")}</p>
              <div className="flex items-center gap-2">
                <pre className="font-mono bg-background border rounded p-1.5 truncate select-all flex-1 min-w-0">
                  {sub.context_ref}
                </pre>
                <Button
                  size="sm"
                  variant="outline"
                  className="h-7 shrink-0 px-2 text-[10px]"
                  onClick={onDownloadContext}
                  disabled={anyDownloading}
                  title={t("download_context_hint")}
                >
                  {isDownloading ? <Loader2 className="h-3 w-3 animate-spin" /> : <Download className="h-3 w-3" />}
                  <span className="ml-1">{t("download_context_btn")}</span>
                </Button>
              </div>
            </div>
            <div>
              <p className="font-semibold text-foreground mb-1">{t("context_sha256_label")}</p>
              {sub.context_sha256 ? (
                <pre
                  className="font-mono bg-background border rounded p-1.5 truncate select-all"
                  title={t("context_sha256_hint")}
                >
                  {sub.context_sha256}
                </pre>
              ) : (
                <p className="text-amber-600 dark:text-amber-400">{t("context_sha256_missing")}</p>
              )}
              {reviewedDigest && reviewedDigest === sub.context_sha256 && (
                <p className="mt-1 flex items-center gap-1 text-emerald-600 dark:text-emerald-400">
                  <ShieldCheck className="h-3.5 w-3.5 shrink-0" />
                  {t("context_sha256_downloaded")}
                </p>
              )}
              {reviewedDigest && sub.context_sha256 && reviewedDigest !== sub.context_sha256 && (
                <p className="mt-1 flex items-start gap-1 text-amber-600 dark:text-amber-400">
                  <TriangleAlert className="h-3.5 w-3.5 shrink-0 mt-px" />
                  <span>{t("context_sha256_stale", { digest: reviewedDigest.slice(0, 12) })}</span>
                </p>
              )}
              {sub.status === "pending_review" && sub.context_sha256 && !reviewedDigest && (
                <p className="mt-1 text-muted-foreground/80">{t("context_sha256_hint")}</p>
              )}
              {sub.context_uploaded_at && (
                <p className="mt-1 text-muted-foreground/80">
                  {t("approve_dialog_uploaded_at")}: {formatAbsolute(sub.context_uploaded_at, locale)}
                </p>
              )}
            </div>
            {sub.image_ref && (
              <div>
                <p className="font-semibold text-foreground mb-1">{t("image_ref_label")}</p>
                <pre className="font-mono bg-background border rounded p-1.5 truncate select-all">{sub.image_ref}</pre>
              </div>
            )}
          </div>

          {sub.build_id && (
            <div>
              <p className="font-semibold text-foreground">{t("table_build_id")}</p>
              <code className="font-mono bg-background border rounded px-1.5 py-0.5">{sub.build_id}</code>
            </div>
          )}

          {sub.status !== "pending_review" && (
            <div className="pt-1 border-t border-border/20 mt-2 flex flex-col gap-1.5">
              <div>
                <span className="font-semibold text-foreground">{t("reviewer")}:</span>{" "}
                <span>{sub.reviewed_by}</span>
              </div>
              {sub.reviewed_at && (
                <div>
                  <span className="font-semibold text-foreground">{t("reviewed_at")}:</span>{" "}
                  <span>
                    {formatAbsolute(sub.reviewed_at, locale)} ({formatRelative(sub.reviewed_at, now, locale)})
                  </span>
                </div>
              )}
              {sub.status === "rejected" && sub.reject_reason && (
                <div className="bg-rose-500/5 border border-rose-500/10 rounded-md p-2 mt-1">
                  <span className="font-semibold text-rose-500 block mb-1">{t("reject_reason")}:</span>
                  <p className="text-foreground whitespace-pre-wrap leading-relaxed">{sub.reject_reason}</p>
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
