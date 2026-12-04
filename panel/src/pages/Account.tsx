import { useState, type FormEvent } from "react";
import { ChevronRight, Link2, UserRound } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { MessageLine } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { ErrorState, Loading } from "@/components/States";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useConfig } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import { cn } from "@/lib/utils";
import { AccountAPITokensCard } from "@/pages/AccountAPITokens";
import { AccountSessionsCard } from "@/pages/AccountSessions";
import { AuthFactorsCard } from "./account/AuthFactorsCard";
import { EmailCard } from "./account/EmailCard";
import { MigrationCard } from "./account/MigrationCard";
import { LinkedState, LinkForm, MinecraftGuide, StaffLinkForm } from "./account/MinecraftLinkCards";
import { PasskeysCard } from "./account/PasskeysCard";

export function Account() {
  const status = useAsync(() => api.linkStatus(), []);
  const myLinks = useAsync(() => api.listMyLinks(), []);
  const passkeys = useAsync(() => api.passkeyList(), []);
  const { identity, refresh } = useTier();
  const cfg = useConfig();
  const { t } = useTranslation("account");
  const reauth = useReauth();

  const [sessionsVersion, setSessionsVersion] = useState(0);
  const [signingOut, setSigningOut] = useState(false);
  const [code, setCode] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Keep the verification response UUID locally because later status reads omit it.
  const [verifiedUUID, setVerifiedUUID] = useState<string | null>(null);
  const [pendingUnlink, setPendingUnlink] = useState<string | null>(null);
  const [unlinking, setUnlinking] = useState(false);
  const [unlinkError, setUnlinkError] = useState<string | null>(null);

  const credentials = passkeys.data?.credentials ?? [];
  const keepLastPasskey = credentials.length === 1 && !identity?.email_verified;
  const links = myLinks.data?.links ?? [];
  const linked = verifiedUUID !== null || links.length > 0 || status.data?.linked === true;
  const keepLastLink =
    identity?.is_admin !== true && links.length <= 1 && !identity?.email_verified && credentials.length === 0;

  async function signOut() {
    if (signingOut) return;
    setSigningOut(true);
    try {
      await api.logout();
    } finally {
      await refresh();
    }
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    const trimmed = code.trim().toUpperCase();
    if (!trimmed || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      const res = await reauth.guard(() => api.linkVerify(trimmed));
      setVerifiedUUID(res.mc_uuid);
      setCode("");
      myLinks.reload();
      status.reload();
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
    } finally {
      setSubmitting(false);
    }
  }

  async function confirmUnlink() {
    if (!pendingUnlink || unlinking) return;
    setUnlinking(true);
    setUnlinkError(null);
    try {
      await reauth.guard(() => api.unlinkMyAccount(pendingUnlink));
      if (verifiedUUID === pendingUnlink) setVerifiedUUID(null);
      setPendingUnlink(null);
      setSessionsVersion((v) => v + 1);
      myLinks.reload();
      status.reload();
    } catch (err) {
      if (!isReauthCancelled(err)) setUnlinkError(humanizeError(err));
    } finally {
      setUnlinking(false);
    }
  }

  const codeForm = <LinkForm code={code} setCode={setCode} submitting={submitting} error={error} onSubmit={submit} />;

  return (
    <>
      <PageHeader icon={UserRound} title={t("title")} subtitle={t("subtitle")} />

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Link2 className="h-4 w-4 text-primary" /> {t("minecraft_link")}
          </CardTitle>
        </CardHeader>
        <CardContent className="text-sm">
          {(() => {
            if (linked) {
              return (
                <LinkedState
                  uuid={verifiedUUID}
                  links={links}
                  staff={identity?.is_admin === true}
                  keepLastLink={keepLastLink}
                  onRequestUnlink={(mcUUID) => {
                    setUnlinkError(null);
                    setPendingUnlink(mcUUID);
                  }}
                />
              );
            }
            if (status.loading && !status.data) {
              return <Loading label={t("checking_link")} />;
            }
            if (status.error) {
              return <ErrorState error={status.error} onRetry={status.reload} />;
            }
            if (identity?.is_admin) {
              return (
                <StaffLinkForm
                  onLinked={(uuid) => {
                    setVerifiedUUID(uuid);
                    myLinks.reload();
                    status.reload();
                    void refresh();
                  }}
                />
              );
            }
            return codeForm;
          })()}
          {identity?.is_admin && !linked && (
            <details className="group mt-4 space-y-3">
              <summary
                className={cn(
                  "flex cursor-pointer list-none items-center gap-2 text-sm font-medium text-muted-foreground",
                  "transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                  "[&::-webkit-details-marker]:hidden",
                )}
              >
                <ChevronRight className="h-4 w-4 shrink-0 transition-transform group-open:rotate-90" />
                {t("staff_code_alternative")}
              </summary>
              {codeForm}
            </details>
          )}
          <Dialog
            open={pendingUnlink !== null}
            onOpenChange={(open) => {
              if (!open && !unlinking) setPendingUnlink(null);
            }}
          >
            <DialogContent hideClose={unlinking}>
              <DialogHeader>
                <DialogTitle>{t("unlink_title")}</DialogTitle>
                <DialogDescription>{pendingUnlink && t("unlink_desc", { uuid: pendingUnlink })}</DialogDescription>
              </DialogHeader>
              {unlinkError && <MessageLine kind="error" message={unlinkError} />}
              <ConfirmFooter
                onCancel={() => setPendingUnlink(null)}
                onConfirm={() => void confirmUnlink()}
                loading={unlinking}
                disabled={unlinking || keepLastLink}
                cancelLabel={t("common:cancel")}
                confirmLabel={t("unlink_confirm")}
              />
            </DialogContent>
          </Dialog>
          <MinecraftGuide />
        </CardContent>
      </Card>

      <EmailCard
        identity={identity}
        reauth={reauth}
        refresh={refresh}
        onSessionsInvalidated={() => setSessionsVersion((v) => v + 1)}
      />

      <PasskeysCard
        passkeys={passkeys}
        credentials={credentials}
        keepLastPasskey={keepLastPasskey}
        reauth={reauth}
        onSessionsInvalidated={() => setSessionsVersion((v) => v + 1)}
      />

      <AuthFactorsCard isOwner={identity?.role === "owner"} />

      {cfg && !cfg.nano && (
        <MigrationCard userId={identity?.user_id} hasPasskey={credentials.length > 0} />
      )}

      <AccountSessionsCard
        version={sessionsVersion}
        staff={identity !== null && identity.role !== "user"}
        onSignOut={() => void signOut()}
        signingOut={signingOut}
      />

      <AccountAPITokensCard />

      {reauth.dialog}
    </>
  );
}
