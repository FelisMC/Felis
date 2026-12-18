import { useTranslation } from "react-i18next";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import type { SubmissionStatus } from "@/lib/types";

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

interface Props {
  status: SubmissionStatus;
}

export function SubmissionStatusBadge({ status }: Props) {
  const { t } = useTranslation("submissions");
  return (
    <Badge variant={STATUS_VARIANT[status]} className="pointer-events-none shrink-0 select-none">
      {t(STATUS_I18N_KEY[status])}
    </Badge>
  );
}
