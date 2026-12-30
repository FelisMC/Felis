import { ChevronRight } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { BackLink } from "@/components/BackLink";
import { PageHeader } from "@/components/PageHeader";
import { EmptyState, ErrorState, Loading, RefreshError } from "@/components/States";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { api } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { useAsync, useReturnToTab } from "@/lib/hooks";
import type { Approval } from "@/lib/types";
import { APPROVAL_VARIANT, approvalRequester, approvalTitle } from "./approvals.utils";

export function ApprovalsPage() {
  const { t } = useTranslation("account");
  const approvals = useAsync(api.listApprovals, []);
  useReturnToTab(approvals.reload);
  const list = approvals.data;

  function renderList() {
    if (!list) return approvals.error ? <ErrorState error={approvals.error} onRetry={approvals.reload} /> : <Loading />;
    if (list.length === 0) return <EmptyState title={t("approvals_empty")} hint={t("approvals_empty_hint")} />;
    return (
      <Card>
        <ul className="divide-y divide-border/60">
          {list.map((approval) => (
            <ApprovalRow key={approval.id} approval={approval} />
          ))}
        </ul>
      </Card>
    );
  }

  return (
    <>
      <PageHeader
        title={t("approvals_title")}
        subtitle={t("approvals_subtitle")}
        back={<BackLink to="/account" label={t("title")} />}
      />
      {!!approvals.error && list && <RefreshError error={approvals.error} />}
      {renderList()}
    </>
  );
}

function ApprovalRow({ approval }: { approval: Approval }) {
  const { t, i18n } = useTranslation("account");
  const pending = approval.status === "pending";
  const when = formatRelative(pending ? approval.expires_at : approval.created_at, serverNow(), i18n.language);
  return (
    <li>
      <Link
        to={`/account/approvals/${approval.id}`}
        className="flex items-center gap-3 px-3.5 py-3 transition-colors hover:bg-accent/50 focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring/40"
      >
        <span className="min-w-0 flex-1 space-y-1">
          <span className="flex flex-wrap items-center gap-2 text-[13px] font-medium text-foreground">
            {approvalTitle(t, approval)}
            <Badge variant={APPROVAL_VARIANT[approval.status]}>{t(`approval_status_${approval.status}`)}</Badge>
          </span>
          <span className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
            <span className="min-w-0 break-all">{approvalRequester(t, approval)}</span>
            <span title={formatAbsolute(pending ? approval.expires_at : approval.created_at, i18n.language)}>
              {t(pending ? "approval_expires" : "approval_requested", { when })}
            </span>
          </span>
        </span>
        <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      </Link>
    </li>
  );
}
