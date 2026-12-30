import { useState, type SubmitEvent } from "react";
import { ExternalLink } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router";
import { AuthLayout } from "@/components/AuthLayout";
import { KeyAccessFields } from "@/components/KeyAccessFields";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Card, CardContent } from "@/components/ui/card";
import { api, humanizeError } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import { keyGrant, NEW_KEY_ACCESS } from "@/lib/keyAccess";
import { useTier } from "@/lib/tier";
import type { OAuthRequest, OAuthRequestInfo } from "@/lib/types";

function readRequest(params: URLSearchParams): OAuthRequest {
  const value = (name: string) => params.get(name) ?? "";
  return {
    response_type: value("response_type"),
    client_id: value("client_id"),
    redirect_uri: value("redirect_uri"),
    code_challenge: value("code_challenge"),
    code_challenge_method: value("code_challenge_method"),
    state: value("state"),
    resource: value("resource"),
  };
}

/** Authorize asks the signed-in person whether an application may act for them; a request that fails its check never leads back to the application. */
export function Authorize() {
  const { t } = useTranslation("account");
  const [params] = useSearchParams();
  const search = `?${params.toString()}`;
  const check = useAsync(() => api.checkOAuthRequest(search), [search]);
  const [returnTo, setReturnTo] = useState<string | null>(null);

  function leave(to: string) {
    setReturnTo(to);
    window.location.assign(to);
  }

  function renderBody() {
    if (returnTo) return <Returning to={returnTo} />;
    if (check.data) return <Consent request={readRequest(params)} info={check.data} onDone={leave} />;
    if (check.error) return <ErrorState error={check.error} />;
    return <Loading />;
  }

  return <AuthLayout title={t("authorize_title")}>{renderBody()}</AuthLayout>;
}

function Consent({ request, info, onDone }: { request: OAuthRequest; info: OAuthRequestInfo; onDone: (to: string) => void }) {
  const { t } = useTranslation("account");
  const { identity } = useTier();
  const [access, setAccess] = useState(NEW_KEY_ACCESS);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const target = info.redirect_target;

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    const grant = keyGrant(access);
    if (!grant || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      onDone((await api.authorizeApplication({ request, ...grant })).redirect_to);
    } catch (err) {
      setError(humanizeError(err));
      setSubmitting(false);
    }
  }

  const facts = [
    { label: t("authorize_target"), value: target, strong: true },
    { label: t("authorize_client"), value: info.client_name || t("authorize_client_unnamed") },
    { label: t("authorize_account"), value: identity?.username ?? "" },
  ];

  return (
    <Card>
      <CardContent className="p-5">
        <form onSubmit={(e) => void submit(e)} className="grid gap-4">
          <dl className="grid gap-2 rounded-md border border-border/60 bg-muted/40 p-3 text-xs">
            {facts.map(({ label, value, strong }) => (
              <div key={label} className="flex items-baseline justify-between gap-4">
                <dt className="shrink-0 text-muted-foreground">{label}</dt>
                <dd className={strong ? "break-all text-right font-mono text-sm font-semibold" : "break-all text-right"}>{value}</dd>
              </div>
            ))}
          </dl>
          <Callout tone="warning">{t(info.this_computer ? "authorize_warning_local" : "authorize_warning", { target })}</Callout>
          <KeyAccessFields access={access} onChange={setAccess} canCreateAdmin={info.can_create_admin} disabled={submitting} />
          <p className="text-xs leading-relaxed text-muted-foreground">{t("authorize_revoke_hint")}</p>
          <InlineError message={error} />
          <div className="grid grid-cols-2 gap-2">
            <Button type="button" variant="outline" disabled={submitting} onClick={() => onDone(info.deny_url)}>
              {t("authorize_deny")}
            </Button>
            <Button type="submit" disabled={access.scope === null} loading={submitting}>
              {t("authorize_submit")}
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}

function Returning({ to }: { to: string }) {
  const { t } = useTranslation("account");
  return (
    <div className="grid gap-3">
      <MessageLine kind="success" message={t("authorize_returning")} />
      <Button variant="outline" asChild>
        <a href={to}>
          <ExternalLink />
          {t("authorize_return")}
        </a>
      </Button>
    </div>
  );
}
