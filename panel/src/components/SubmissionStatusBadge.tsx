import { useTranslation } from "react-i18next";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import type { Submission, SubmissionStatus } from "@/lib/types";

const STATUS_VARIANT: Record<SubmissionStatus, NonNullable<BadgeProps["variant"]>> = {
  pending_review: "warning",
  approved: "success",
  rejected: "destructive",
};

const STATUS_I18N_KEY: Record<SubmissionStatus, string> = {
  pending_review: "status_pending_review",
  approved: "status_approved",
  rejected: "status_rejected",
};

export function SubmissionStatusBadge({ submission }: { submission: Submission }) {
  const { t } = useTranslation("submissions");
  const awaitingFile = submission.status === "pending_review" && !submission.context_sha256;
  return (
    <Badge
      variant={awaitingFile ? "muted" : STATUS_VARIANT[submission.status]}
      className="pointer-events-none shrink-0 select-none"
    >
      {t(awaitingFile ? "status_awaiting_file" : STATUS_I18N_KEY[submission.status])}
    </Badge>
  );
}
