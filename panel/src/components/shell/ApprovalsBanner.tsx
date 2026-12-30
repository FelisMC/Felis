import { ClipboardCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link, useLocation } from "react-router";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import { useAsync, useReturnToTab } from "@/lib/hooks";

/** ApprovalsBanner counts the requests that wait for this person; it reads them on navigation, because a timer would keep an idle session alive. */
export function ApprovalsBanner() {
  const { t } = useTranslation("account");
  const { pathname } = useLocation();
  const approvals = useAsync(api.listApprovals, [pathname], { keepPrevious: true });
  useReturnToTab(approvals.reload);
  const waiting = approvals.data?.filter(({ status }) => status === "pending").length ?? 0;
  if (waiting === 0 || pathname.startsWith("/account/approvals")) return null;
  return (
    <div
      role="status"
      className="flex animate-slide-down flex-wrap items-center justify-between gap-2 border-b border-primary/25 bg-primary/5 px-4 py-2 text-xs text-foreground"
    >
      <span className="flex min-w-0 items-center gap-2">
        <ClipboardCheck className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
        {t("approvals_waiting", { count: waiting })}
      </span>
      <Button size="sm" variant="outline" asChild>
        <Link to="/account/approvals">{t("approvals_review")}</Link>
      </Button>
    </div>
  );
}
