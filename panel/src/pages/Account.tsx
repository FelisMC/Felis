import { useState, type SubmitEvent } from "react";
import { Link2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router";
import { AdminConsoleNotice } from "@/components/AdminConsole";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { PageHeader } from "@/components/PageHeader";
import { ErrorState, Loading } from "@/components/States";
import { Callout } from "@/components/ui/callout";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { DisclosureSummary } from "@/components/ui/disclosure-summary";
import { api, errorCode, humanizeError } from "@/lib/api";
import { useAsync, useConfig } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import { AccountAPITokensCard } from "@/pages/AccountAPITokens";
import { AccountSessionsCard } from "@/pages/AccountSessions";
import { AuthFactorsCard } from "./account/AuthFactorsCard";
import { EmailCard } from "./account/EmailCard";
import { MigrationCard } from "./account/MigrationCard";
import { LinkedState, LinkForm, MinecraftGuide, StaffLinkForm } from "./account/MinecraftLinkCards";
import { PasskeysCard } from "./account/PasskeysCard";
import { ProfileCard } from "./account/ProfileCard";
import { lacksSignInMethod, mustKeepLastLink, mustKeepLastPasskey, withConfirmedEmail, type ConfirmedEmail } from "./account/account.utils";

export function Account() {
  const status = useAsync(() => api.linkStatus(), []);
  const myLinks = useAsync(() => api.listMyLinks(), []);
  const passkeys = useAsync(() => api.passkeyList(), []);
  const { identity: known, revalidate } = useTier();
  const [confirmedEmail, setConfirmedEmail] = useState<ConfirmedEmail | null>(null);
  const identity = withConfirmedEmail(known, confirmedEmail);
  const isOwner = identity?.role === "owner";
  const totp = useAsync(() => api.totpStatus(), []);
  const ownerPassword = useAsync(async () => (isOwner ? api.ownerPasswordStatus() : { enabled: false }), [isOwner]);
  const cfg = useConfig();
  const { t } = useTranslation("account");

  const [sessionsVersion, setSessionsVersion] = useState(0);
  const [code, setCode] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Keep the verification response UUID locally because later status reads omit it.
  const [verifiedUUID, setVerifiedUUID] = useState<string | null>(null);
  const [pendingUnlink, setPendingUnlink] = useState<string | null>(null);
  // The sign-in page adds ?code=1 when a binding code from the game is still unused.
  const codeWaiting = useSearchParams()[0].has("code") && verifiedUUID === null;

  const credentials = passkeys.data?.credentials ?? [];
  const passkeyAvailable = identity?.passkey_available !== false;
  const mailAvailable = identity?.mail_available !== false;
  const usablePasskeys = credentials.filter((cred) => cred.usable).length;
  const methods = {
    email: identity?.email_verified === true && mailAvailable,
    usablePasskeys,
    totp: totp.data?.enabled === true,
    password: ownerPassword.data?.enabled === true,
  };
  const keepLastPasskey = mustKeepLastPasskey(methods);
  const links = myLinks.data?.links ?? [];
  const linked = verifiedUUID !== null || links.length > 0 || status.data?.linked === true;
  const confirmPending = identity?.is_admin === true && links.some((link) => !link.confirmed);
  const keepLastLink = mustKeepLastLink(identity, links, methods);
  const methodsKnown = [status, myLinks, passkeys, totp, ownerPassword].every((read) => read.data);
  const locksOut = methodsKnown && !linked && lacksSignInMethod(methods);

  function reloadLinks() {
    myLinks.reload();
    status.reload();
  }

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    const trimmed = code.trim().toUpperCase();
    if (!trimmed || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      const res = await api.linkVerify(trimmed);
      setVerifiedUUID(res.mc_uuid);
      setCode("");
      reloadLinks();
    } catch (err) {
      setError(errorCode(err) === "invalid_code" ? t("auth:bind_code_invalid") : humanizeError(err));
      reloadLinks();
    } finally {
      setSubmitting(false);
    }
  }

  async function unlink() {
    if (!pendingUnlink) return;
    await api.unlinkMyAccount(pendingUnlink);
    if (verifiedUUID === pendingUnlink) setVerifiedUUID(null);
    setSessionsVersion((v) => v + 1);
    reloadLinks();
    void revalidate();
  }

  async function adoptEmail(email: string) {
    setConfirmedEmail({ email, before: known });
    await revalidate();
  }

  const codeForm = <LinkForm code={code} setCode={setCode} submitting={submitting} error={error} onSubmit={submit} />;

  function renderLink() {
    if (linked) {
      return (
        <>
          <LinkedState
            uuid={verifiedUUID}
            links={links}
            staff={identity?.is_admin === true}
            keepLastLink={keepLastLink}
            onRequestUnlink={setPendingUnlink}
          />
          {!!myLinks.error && <ErrorState error={myLinks.error} onRetry={myLinks.reload} />}
        </>
      );
    }
    if (status.loading && !status.data) return <Loading label={t("checking_link")} />;
    if (status.error) return <ErrorState error={status.error} onRetry={status.reload} />;
    if (!identity?.is_admin) return codeForm;
    return (
      <StaffLinkForm
        onLinked={(uuid) => {
          setVerifiedUUID(uuid);
          reloadLinks();
          void revalidate();
        }}
      />
    );
  }

  return (
    <>
      <PageHeader title={t("title")} subtitle={t("subtitle")} />

      {cfg?.nano && <AdminConsoleNotice />}
      {locksOut && <Callout tone="warning">{t("no_sign_in_method")}</Callout>}

      {identity && <ProfileCard identity={identity} collaborators={cfg?.nano === false} />}

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Link2 className="h-4 w-4 text-primary" /> {t("minecraft_link")}
          </CardTitle>
        </CardHeader>
        <CardContent className="text-sm">
          {renderLink()}
          {identity?.is_admin && !linked && (
            <details className="group mt-4 open:space-y-3" open={codeWaiting}>
              <DisclosureSummary>{t("staff_code_alternative")}</DisclosureSummary>
              {codeForm}
            </details>
          )}
          {links.length > 0 && !confirmPending && (
            <details className="group mt-4 border-t border-border pt-4 open:space-y-3" open={codeWaiting}>
              <DisclosureSummary>{t("link_another")}</DisclosureSummary>
              <p className="text-muted-foreground">{t("link_another_desc")}</p>
              {codeForm}
            </details>
          )}
          {confirmPending && (
            <div className="mt-4 space-y-3 border-t border-border pt-4">
              <p className="text-muted-foreground">{t("staff_confirm_link_desc")}</p>
              {codeForm}
            </div>
          )}
          <MinecraftGuide />
        </CardContent>
      </Card>

      <EmailCard
        identity={identity}
        mailAvailable={mailAvailable}
        onVerified={adoptEmail}
        onSessionsInvalidated={() => setSessionsVersion((v) => v + 1)}
      />

      <PasskeysCard
        passkeys={passkeys}
        credentials={credentials}
        available={passkeyAvailable}
        keepLastPasskey={keepLastPasskey}
        onSessionsInvalidated={() => setSessionsVersion((v) => v + 1)}
      />

      <AuthFactorsCard
        username={identity?.username ?? ""}
        isOwner={isOwner}
        totp={totp}
        ownerPassword={ownerPassword}
        onSessionsInvalidated={() => setSessionsVersion((v) => v + 1)}
      />

      {cfg && !cfg.nano && (
        <MigrationCard
          userId={identity?.user_id}
          hasPasskey={passkeyAvailable && usablePasskeys > 0}
          hasTOTP={methods.totp}
          mailWorks={methods.email}
        />
      )}

      <AccountSessionsCard version={sessionsVersion} onSessionsInvalidated={() => setSessionsVersion((v) => v + 1)} />

      <AccountAPITokensCard version={sessionsVersion} />

      <ConfirmDialog
        open={pendingUnlink !== null}
        onOpenChange={() => setPendingUnlink(null)}
        title={t("unlink_title")}
        description={
          pendingUnlink && t(identity?.username === pendingUnlink ? "unlink_desc_renames" : "unlink_desc", { uuid: pendingUnlink })
        }
        confirmLabel={t("unlink_confirm")}
        confirmDisabled={keepLastLink}
        onConfirm={unlink}
      />
    </>
  );
}
