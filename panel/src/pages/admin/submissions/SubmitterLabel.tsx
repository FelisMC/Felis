import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import type { Submission } from "@/lib/types";

export function SubmitterLabel({ submission }: { submission: Submission }) {
  const { t } = useTranslation("admin");
  const state = submission.submitter_state;
  return (
    <span className="flex min-w-0 items-center gap-1.5 text-muted-foreground" title={submission.submitted_by}>
      <span className="truncate">{submission.submitter_name || submission.submitted_by}</span>
      {state && state !== "active" && (
        <Badge variant="outline" className="shrink-0">
          {t(`submitter_state_${state}`)}
        </Badge>
      )}
    </span>
  );
}
