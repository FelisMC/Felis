import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useParams } from "react-router";
import { BackLink } from "@/components/BackLink";
import { CopyField } from "@/components/CopyButton";
import { HostTaskStatus } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { ErrorState, Loading, NotFound } from "@/components/States";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Card, CardContent, CardFooter } from "@/components/ui/card";
import { api, errorCode, humanizeError, isNotFound } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { JobStatus } from "@/lib/domain";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { STATUS_POLL_FAST_MS, useAsync, usePolling } from "@/lib/hooks";
import type { Approval } from "@/lib/types";
import { answerError, APPROVAL_VARIANT, approvalRequester, approvalTitle, issuedCredential, startedTask } from "./approvals.utils";

/** MASKED stands for a credential in a request that the API shows. */
const MASKED = "••••••";

interface Decision {
  approval: Approval;
  answer?: unknown;
}

export function ApprovalPage() {
  const { t } = useTranslation("account");
  const id = useParams().id ?? "";
  const loaded = useAsync(() => api.getApproval(id), [id]);
  const [decision, setDecision] = useState<Decision | null>(null);
  const [busy, setBusy] = useState<"approve" | "deny" | null>(null);
  const [error, setError] = useState<string | null>(null);

  // The decision's answer no longer carries what the request sent.
  const approval = decision ? { ...loaded.data, ...decision.approval } : loaded.data;
  const unreadable = !approval && errorCode(loaded.error) === "approval_unreadable";
  const pending = unreadable || approval?.status === "pending";

  async function decide(kind: "approve" | "deny") {
    setBusy(kind);
    setError(null);
    try {
      setDecision(kind === "approve" ? await api.approveRequest(id) : { approval: await api.denyRequest(id) });
    } catch (err) {
      setError(humanizeError(err));
      if (errorCode(err) === "approval_decided") loaded.reload();
    } finally {
      setBusy(null);
    }
  }

  function renderBody() {
    if (unreadable) return <MessageLine kind="error" message={humanizeError(loaded.error)} />;
    if (isNotFound(loaded.error)) {
      return (
        <NotFound
          title={t("approval_missing")}
          body={t("approval_missing_hint")}
          linkTo="/account/approvals"
          linkLabel={t("approvals_title")}
        />
      );
    }
    if (!approval) return loaded.error ? <ErrorState error={loaded.error} onRetry={loaded.reload} /> : <Loading />;
    return (
      <>
        {pending ? <Callout tone="warning">{t("approval_warning")}</Callout> : <Outcome approval={approval} answer={decision?.answer} />}
        <RequestCard approval={approval} />
      </>
    );
  }

  return (
    <>
      <PageHeader
        title={approval ? approvalTitle(t, approval) : t("approval_title")}
        subtitle={approval && approvalRequester(t, approval)}
        back={<BackLink to="/account/approvals" label={t("approvals_title")} />}
      />
      {renderBody()}
      {error && <MessageLine kind="error" message={error} />}
      {pending && (
        <div className="flex flex-wrap gap-2">
          {!unreadable && (
            <Button loading={busy === "approve"} disabled={busy !== null} onClick={() => void decide("approve")}>
              {t("approval_approve")}
            </Button>
          )}
          <Button variant="outline" loading={busy === "deny"} disabled={busy !== null} onClick={() => void decide("deny")}>
            {t("approval_deny")}
          </Button>
        </div>
      )}
    </>
  );
}

function RequestCard({ approval }: { approval: Approval }) {
  const { t, i18n } = useTranslation("account");
  const sent = JSON.stringify(approval.body ?? approval.task ?? {}, null, 2);
  const names = Object.entries(approval.names ?? {});
  const absolute = (at: string) => formatAbsolute(at, i18n.language);
  const withDistance = (at: string) => `${absolute(at)} (${formatRelative(at, serverNow(), i18n.language)})`;
  const times = [
    { label: t("approval_requested_at"), text: withDistance(approval.created_at) },
    approval.decided_at
      ? { label: t("approval_decided_at"), text: absolute(approval.decided_at) }
      : { label: t("approval_expires_at"), text: withDistance(approval.expires_at) },
  ];
  return (
    <Card>
      <CardContent>
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-xs">
          <dt className="text-muted-foreground">{t("approval_status")}</dt>
          <dd>
            <Badge variant={APPROVAL_VARIANT[approval.status]}>{t(`approval_status_${approval.status}`)}</Badge>
          </dd>
          <dt className="text-muted-foreground">{t("approval_request")}</dt>
          <dd className="break-all font-mono">{`${approval.method} ${approval.path}`}</dd>
          {names.map(([id, name]) => (
            <div key={id} className="contents">
              <dt className="text-muted-foreground">{t("approval_account")}</dt>
              <dd className="break-all">
                {name} <span className="font-mono text-muted-foreground">{id}</span>
              </dd>
            </div>
          ))}
          {times.map(({ label, text }) => (
            <div key={label} className="contents">
              <dt className="text-muted-foreground">{label}</dt>
              <dd>{text}</dd>
            </div>
          ))}
        </dl>
      </CardContent>
      {sent !== "{}" && (
        <CardFooter className="grid gap-2">
          <p className="text-xs font-medium">{t("approval_body")}</p>
          <pre className="max-h-96 overflow-auto whitespace-pre-wrap wrap-anywhere font-mono text-xs">{sent}</pre>
          {sent.includes(MASKED) && <p className="text-[11px] text-muted-foreground">{t("approval_body_hint")}</p>}
        </CardFooter>
      )}
    </Card>
  );
}

function StartedTask({ id }: { id: string }) {
  const task = useAsync(() => api.nodeTask(id), [id], { coalesce: true });
  usePolling(task.reload, !task.data || task.data.state === JobStatus.Running ? STATUS_POLL_FAST_MS : null);
  if (!task.data) return <Loading />;
  return <HostTaskStatus task={task.data} unreachable={!!task.error} />;
}

function Outcome({ approval, answer }: { approval: Approval; answer: unknown }) {
  const { t } = useTranslation("account");
  if (approval.status === "failed") return <MessageLine kind="error" message={humanizeError(answerError(approval, answer))} />;
  if (approval.status !== "done") return <Callout>{t(`approval_${approval.status}_desc`)}</Callout>;
  const task = startedTask(approval, answer);
  if (task) return <StartedTask id={task} />;
  const credential = issuedCredential(answer);
  return (
    <>
      <MessageLine kind="success" message={t("approval_done")} />
      {credential && (
        <Callout tone="warning">
          <p>{t("approval_credential")}</p>
          <CopyField text={credential} label={t("api_token_copy")} />
        </Callout>
      )}
    </>
  );
}
