import { Download, Loader2, ShieldCheck, TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { MessageLine } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { formatAbsolute, formatRelative } from "@/lib/format";
import type { Submission } from "@/lib/types";

interface ApproveSubmissionDialogProps {
  submission: Submission | null;
  reviewedDigest?: string;
  locale: string;
  now: number;
  busy: boolean;
  approving: boolean;
  downloading: boolean;
  anyDownloading: boolean;
  error: string | null;
  onOpenChange: (open: boolean) => void;
  onDownloadContext: () => void;
  onConfirm: (expectedDigest: string) => void;
}

function DownloadNote({
  submission,
  reviewedDigest,
  busy,
  downloading,
  anyDownloading,
  onDownloadContext,
}: Pick<
  ApproveSubmissionDialogProps,
  "reviewedDigest" | "busy" | "downloading" | "anyDownloading" | "onDownloadContext"
> & { submission: Submission }) {
  const { t } = useTranslation("admin");
  if (!submission.context_sha256) {
    return <p className="text-xs text-amber-600 dark:text-amber-400">{t("context_sha256_missing")}</p>;
  }
  if (reviewedDigest === submission.context_sha256) {
    return (
      <div className="rounded-md border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs text-emerald-700 dark:text-emerald-300 flex items-start gap-2">
        <ShieldCheck className="h-4 w-4 shrink-0 mt-0.5" />
        <span>{t("approve_dialog_verified")}</span>
      </div>
    );
  }
  const stale = !!reviewedDigest;
  return (
    <div
      className={
        stale
          ? "rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300 space-y-2"
          : "rounded-md border border-border bg-muted/30 p-3 text-xs space-y-2"
      }
    >
      <p className={stale ? "flex items-start gap-2" : "text-muted-foreground leading-relaxed"}>
        {stale && <TriangleAlert className="h-4 w-4 shrink-0 mt-0.5" />}
        <span>
          {stale
            ? t("context_sha256_stale", { digest: (reviewedDigest ?? "").slice(0, 12) })
            : t("approve_dialog_download_optional")}
        </span>
      </p>
      <Button type="button" size="sm" variant="outline" onClick={onDownloadContext} disabled={anyDownloading || busy}>
        {downloading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
        <span className="ml-1.5">{t("download_context_btn")}</span>
      </Button>
    </div>
  );
}

export function ApproveSubmissionDialog({
  submission,
  reviewedDigest,
  locale,
  now,
  busy,
  approving,
  downloading,
  anyDownloading,
  error,
  onOpenChange,
  onDownloadContext,
  onConfirm,
}: ApproveSubmissionDialogProps) {
  const { t } = useTranslation("admin");
  const open = submission !== null;
  const digest = submission?.context_sha256 ?? "";
  const uploadedAt = submission?.context_uploaded_at ?? submission?.created_at;

  function handleSubmit(e?: React.FormEvent) {
    e?.preventDefault();
    if (!digest || busy) return;
    onConfirm(digest);
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("approve_dialog_title")}</DialogTitle>
          <DialogDescription>{t("approve_dialog_desc")}</DialogDescription>
        </DialogHeader>
        {submission && (
          <form onSubmit={handleSubmit} className="space-y-4 text-xs">
            <div className="space-y-2 rounded-md border bg-muted/20 p-3">
              <div className="flex items-center justify-between gap-2">
                <span className="font-semibold text-foreground">{submission.display_name}</span>
                <span className="text-muted-foreground">{submission.submitted_by}</span>
              </div>
              {uploadedAt && (
                <div className="text-muted-foreground">
                  <span className="font-medium text-foreground">{t("approve_dialog_uploaded_at")}:</span>{" "}
                  <span>
                    {formatAbsolute(uploadedAt, locale)} ({formatRelative(uploadedAt, now, locale)})
                  </span>
                </div>
              )}
              {submission.context_sha256 && (
                <div>
                  <p className="font-medium text-foreground mb-1">{t("context_sha256_label")}</p>
                  <pre className="font-mono bg-background border rounded p-1.5 overflow-x-auto select-all">
                    {submission.context_sha256}
                  </pre>
                </div>
              )}
            </div>

            <DownloadNote
              submission={submission}
              reviewedDigest={reviewedDigest}
              busy={busy}
              downloading={downloading}
              anyDownloading={anyDownloading}
              onDownloadContext={onDownloadContext}
            />

            {error && <MessageLine kind="error" message={error} compact />}

            <ConfirmFooter
              onCancel={() => onOpenChange(false)}
              onConfirm={() => handleSubmit()}
              disabled={busy || !digest}
              loading={approving}
              cancelLabel={t("common:cancel")}
              confirmLabel={t("approve_dialog_submit")}
            />
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
