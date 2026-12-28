import { Trash2, Upload } from "lucide-react";
import { useTranslation } from "react-i18next";
import { BuildError } from "@/components/BuildError";
import { BuildStatusBadge } from "@/components/BuildStatusBadge";
import { ExpandToggle } from "@/components/ExpandToggle";
import { InlineConfirm } from "@/components/InlineConfirm";
import { SubmissionStatusBadge } from "@/components/SubmissionStatusBadge";
import { Button } from "@/components/ui/button";
import { buildErrorCause } from "@/lib/buildError";
import { formatAbsolute, formatRelative } from "@/lib/format";
import type { Submission } from "@/lib/types";
import { cn } from "@/lib/utils";

function failedHintKey(error = ""): string {
  return buildErrorCause(error) === "scan" ? "build_failed_scan_hint" : "build_failed_hint";
}

export function MySubmissionRow({
  sub,
  locale,
  now,
  isExpanded,
  onToggleExpand,
  confirmingWithdraw,
  withdrawing,
  anyWithdrawing,
  onRequestWithdraw,
  onCancelWithdraw,
  onConfirmWithdraw,
  onContinueUpload,
}: {
  sub: Submission;
  locale: string;
  now: number;
  isExpanded: boolean;
  onToggleExpand: () => void;
  confirmingWithdraw: boolean;
  withdrawing: boolean;
  anyWithdrawing: boolean;
  onRequestWithdraw: () => void;
  onCancelWithdraw: () => void;
  onConfirmWithdraw: () => void;
  onContinueUpload: () => void;
}) {
  const { t } = useTranslation("submissions");

  return (
    <div className="flex flex-col">
      <div
        onClick={onToggleExpand}
        className={cn(
          "grid grid-cols-1 md:grid-cols-12 gap-3 px-4 py-3.5 items-center cursor-pointer transition-colors text-sm hover:bg-muted/30",
          isExpanded && "bg-muted/20",
        )}
      >
        <div className="col-span-1 md:col-span-6 flex items-center gap-2 min-w-0">
          <ExpandToggle
            expanded={isExpanded}
            onToggle={onToggleExpand}
            label={sub.display_name}
            className="text-muted-foreground/80"
          />
          <div className="truncate flex flex-col">
            <span className="font-medium text-foreground truncate" title={sub.display_name}>
              {sub.display_name}
            </span>
            <span className="font-mono text-[10px] text-muted-foreground/75 truncate mt-0.5">
              ID: {sub.id}
            </span>
          </div>
        </div>

        <div className="col-span-1 md:col-span-3 md:text-center">
          <SubmissionStatusBadge submission={sub} />
        </div>

        <div className="col-span-1 md:col-span-3 text-muted-foreground text-xs" title={formatAbsolute(sub.created_at, locale)}>
          {formatRelative(sub.created_at, now, locale)}
        </div>
      </div>

      {isExpanded && (
        <div className="px-10 py-3 bg-muted/20 border-t border-b border-border/40 text-xs text-muted-foreground space-y-2">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <div>
              <p className="font-semibold text-foreground mb-1">{t("field_context_ref")}</p>
              <pre className="font-mono bg-background border rounded p-1.5 truncate select-all">{sub.context_ref}</pre>
            </div>
            {sub.context_sha256 && (
              <div>
                <p className="font-semibold text-foreground mb-1">{t("field_context_sha256")}</p>
                <pre className="font-mono bg-background border rounded p-1.5 truncate select-all" title={t("field_context_sha256_hint")}>
                  {sub.context_sha256}
                </pre>
              </div>
            )}
            {sub.image_ref && (
              <div>
                <p className="font-semibold text-foreground mb-1">{t("field_image_ref")}</p>
                <pre className="font-mono bg-background border rounded p-1.5 truncate select-all">{sub.image_ref}</pre>
              </div>
            )}
          </div>

          {sub.status === "pending_review" && !sub.context_sha256 && (
            <div className="pt-2 border-t border-border/20 mt-2 flex flex-wrap items-center justify-between gap-2">
              <span className="text-[11px] text-muted-foreground/80">{t("awaiting_file_hint")}</span>
              <Button variant="outline" size="sm" className="h-7 shrink-0" onClick={onContinueUpload}>
                <Upload />
                {t("resume_btn")}
              </Button>
            </div>
          )}

          {sub.status === "pending_review" && (
            <div className="pt-2 border-t border-border/20 mt-2 flex flex-wrap items-center justify-between gap-2">
              <span className="text-[11px] text-muted-foreground/80">{t("withdraw_hint")}</span>
              {confirmingWithdraw ? (
                <InlineConfirm
                  open={true}
                  confirming={withdrawing}
                  onConfirm={onConfirmWithdraw}
                  onCancel={onCancelWithdraw}
                  confirmLabel={t("withdraw_confirm")}
                  cancelLabel={t("withdraw_cancel")}
                  className="flex shrink-0 items-center gap-1"
                />
              ) : (
                <Button
                  variant="outline"
                  size="sm"
                  className="h-7 shrink-0 border-destructive/30 text-destructive hover:bg-destructive/10 hover:text-destructive"
                  onClick={onRequestWithdraw}
                  disabled={anyWithdrawing}
                  title={t("withdraw_hint")}
                >
                  <Trash2 />
                  {t("withdraw_btn")}
                </Button>
              )}
            </div>
          )}

          {sub.status !== "pending_review" && (
            <div className="pt-1 border-t border-border/20 mt-2 flex flex-col gap-1.5">
              {sub.reviewed_by && (
                <div>
                  <span className="font-semibold text-foreground mr-1.5">{t("table_reviewed_by")}:</span>
                  <code className="font-mono text-muted-foreground">{sub.reviewed_by}</code>
                  {sub.reviewed_at && (
                    <span className="text-[10px] text-muted-foreground/60 ml-2">
                      ({formatAbsolute(sub.reviewed_at, locale)})
                    </span>
                  )}
                </div>
              )}
              {sub.status === "rejected" && sub.reject_reason && (
                <div className="text-rose-500 font-medium">
                  <span className="font-semibold text-foreground mr-1.5">{t("table_reject_reason")}:</span>
                  {sub.reject_reason}
                </div>
              )}
            </div>
          )}

          {sub.build_id && sub.build_status && (
            <div className="pt-1 border-t border-border/20 mt-2 flex flex-col gap-1.5">
              <div className="flex items-center gap-2 flex-wrap">
                <span className="font-semibold text-foreground">{t("table_build_status")}:</span>
                <BuildStatusBadge status={sub.build_status} className="pointer-events-none select-none">
                  {t(`build_status_${sub.build_status}`)}
                </BuildStatusBadge>
                <code className="font-mono text-[10px] text-muted-foreground/75">{sub.build_id}</code>
              </div>
              {sub.build_status === "failed" && sub.build_error && (
                <div className="space-y-1 font-medium text-rose-500">
                  <p className="font-semibold text-foreground">{t("table_build_error")}:</p>
                  <BuildError error={sub.build_error} />
                </div>
              )}
              {sub.build_status === "failed" && <p>{t(failedHintKey(sub.build_error))}</p>}
              {sub.build_status === "succeeded" && <p>{t("build_succeeded_hint")}</p>}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
