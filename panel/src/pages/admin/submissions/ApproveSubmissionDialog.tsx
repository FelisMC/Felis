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
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatAbsolute, formatRelative } from "@/lib/format";
import type { Submission } from "@/lib/types";

interface ApproveSubmissionDialogProps {
  submission: Submission | null;
  reviewedDigest?: string;
  manualDigest: string;
  locale: string;
  now: number;
  busy: boolean;
  approving: boolean;
  downloading: boolean;
  anyDownloading: boolean;
  error: string | null;
  onOpenChange: (open: boolean) => void;
  onManualDigestChange: (digest: string) => void;
  onDownloadContext: () => void;
  onConfirm: (expectedDigest: string) => void;
}

const SHA256_HEX_RE = /^[0-9a-f]{64}$/;

type VerificationState = "none" | "verified" | "stale" | "unverified";

function verificationStateOf(sub: Submission | null, reviewedDigest?: string): VerificationState {
  if (!sub || !sub.context_sha256) return "none";
  if (!reviewedDigest) return "unverified";
  return reviewedDigest === sub.context_sha256 ? "verified" : "stale";
}

export function isValidSha256Hex(raw: string): boolean {
  return SHA256_HEX_RE.test(raw.trim().toLowerCase());
}

function resolvedApprovalDigest(
  state: VerificationState,
  reviewedDigest: string | undefined,
  manualDigest: string,
): string | null {
  switch (state) {
    case "verified":
      return reviewedDigest ?? null;
    case "unverified": {
      const normalized = manualDigest.trim().toLowerCase();
      return isValidSha256Hex(normalized) ? normalized : null;
    }
    case "stale":
    case "none":
      return null;
  }
}

interface VerificationPanelProps {
  state: VerificationState;
  reviewedDigest?: string;
  manualDigest: string;
  busy: boolean;
  downloading: boolean;
  anyDownloading: boolean;
  onManualDigestChange: (digest: string) => void;
  onDownloadContext: () => void;
}

function VerificationPanel({
  state,
  reviewedDigest,
  manualDigest,
  busy,
  downloading,
  anyDownloading,
  onManualDigestChange,
  onDownloadContext,
}: VerificationPanelProps) {
  const { t } = useTranslation("admin");
  const downloadIcon = downloading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />;

  switch (state) {
    case "verified":
      return (
        <div className="rounded-md border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs text-emerald-700 dark:text-emerald-300 flex items-start gap-2">
          <ShieldCheck className="h-4 w-4 shrink-0 mt-0.5" />
          <span>{t("approve_dialog_verified")}</span>
        </div>
      );
    case "stale":
      return (
        <div className="rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300 space-y-2">
          <p className="flex items-start gap-2">
            <TriangleAlert className="h-4 w-4 shrink-0 mt-0.5" />
            <span>{t("context_sha256_stale", { digest: (reviewedDigest ?? "").slice(0, 12) })}</span>
          </p>
          <Button type="button" size="sm" variant="outline" onClick={onDownloadContext} disabled={anyDownloading || busy}>
            {downloadIcon}
            <span className="ml-1.5">{t("download_context_btn")}</span>
          </Button>
        </div>
      );
    case "unverified":
      return (
        <div className="rounded-md border border-border bg-muted/30 p-3 text-xs space-y-3">
          <p className="text-muted-foreground leading-relaxed">{t("approve_dialog_need_download")}</p>
          <Button type="button" size="sm" variant="outline" onClick={onDownloadContext} disabled={anyDownloading || busy}>
            {downloadIcon}
            <span className="ml-1.5">{t("download_context_btn")}</span>
          </Button>
          <div className="space-y-1.5">
            <Label htmlFor="approveDigestInput">{t("approve_dialog_manual_label")}</Label>
            <Input
              id="approveDigestInput"
              value={manualDigest}
              onChange={(e) => onManualDigestChange(e.target.value)}
              placeholder={t("approve_dialog_manual_placeholder")}
              className="font-mono text-xs"
              disabled={busy}
              autoComplete="off"
              spellCheck={false}
            />
          </div>
        </div>
      );
    case "none":
      return (
        <p className="text-xs text-amber-600 dark:text-amber-400">{t("context_sha256_missing")}</p>
      );
  }
}

export function ApproveSubmissionDialog({
  submission,
  reviewedDigest,
  manualDigest,
  locale,
  now,
  busy,
  approving,
  downloading,
  anyDownloading,
  error,
  onOpenChange,
  onManualDigestChange,
  onDownloadContext,
  onConfirm,
}: ApproveSubmissionDialogProps) {
  const { t } = useTranslation("admin");
  const open = submission !== null;
  const state = verificationStateOf(submission, reviewedDigest);
  const targetDigest = resolvedApprovalDigest(state, reviewedDigest, manualDigest);
  const uploadedAt = submission?.context_uploaded_at ?? submission?.created_at;

  function handleSubmit(e?: React.FormEvent) {
    e?.preventDefault();
    if (!targetDigest || busy) return;
    onConfirm(targetDigest);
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

            <VerificationPanel
              state={state}
              reviewedDigest={reviewedDigest}
              manualDigest={manualDigest}
              busy={busy}
              downloading={downloading}
              anyDownloading={anyDownloading}
              onManualDigestChange={onManualDigestChange}
              onDownloadContext={onDownloadContext}
            />

            {error && <MessageLine kind="error" message={error} compact />}

            <ConfirmFooter
              onCancel={() => onOpenChange(false)}
              onConfirm={() => handleSubmit()}
              disabled={busy || !targetDigest}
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
