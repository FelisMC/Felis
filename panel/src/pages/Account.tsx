import { useState, useRef, useEffect, type FormEvent } from "react";
import { CheckCircle2, Link2, UserRound, Mail, Fingerprint, Trash2, KeyRound, ChevronRight } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Loading, ErrorState } from "@/components/States";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { MessageLine, InlineError } from "@/components/MessageLine";
import { PageHeader } from "@/components/PageHeader";
import { api, clientError, humanizeError } from "@/lib/api";
import { formatAbsolute } from "@/lib/format";
import type { PasskeyCredential } from "@/lib/types";
import { useAsync, useConfig } from "@/lib/hooks";
import { AccountSessionsCard } from "@/pages/AccountSessions";
import { AccountAPITokensCard } from "@/pages/AccountAPITokens";
import { isReauthCancelled, isReauthRequired, useReauth } from "@/components/ReauthDialog";
import { useTier } from "@/lib/tier";
import { base64urlToBytes, bytesToBase64url, cn } from "@/lib/utils";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { LinkedState, LinkForm, MinecraftGuide, StaffLinkForm, StepBadge } from "./account/MinecraftLinkCards";
import { MigrationCard } from "./account/MigrationCard";
import { AuthFactorsCard } from "./account/AuthFactorsCard";

// Players redeem a code proven in-game. Staff can designate a role from a
// configured authentication source after their panel login is established.

export function Account() {
  const status = useAsync(() => api.linkStatus(), []);
  const myLinks = useAsync(() => api.listMyLinks(), []);
  const { identity, refresh } = useTier();
  const cfg = useConfig();
  const { t, i18n } = useTranslation("account");
  // Adding or removing a passkey and changing the email ask for a fresh proof
  // of a factor first (ReauthDialog).
  const reauth = useReauth();

  // Email verification state. A verified address is changed through the same
  // two steps, opened with changingEmail.
  const [emailInput, setEmailInput] = useState("");
  const [otpCodeInput, setOtpCodeInput] = useState("");
  const [emailSending, setEmailSending] = useState(false);
  const [emailVerifying, setEmailVerifying] = useState(false);
  const [emailError, setEmailError] = useState<string | null>(null);
  const [emailSent, setEmailSent] = useState(false);
  const [sentEmailAddress, setSentEmailAddress] = useState("");
  const [initializedEmail, setInitializedEmail] = useState(false);
  const [changingEmail, setChangingEmail] = useState(false);

  useEffect(() => {
    if (identity?.email && !initializedEmail) {
      setEmailInput(identity.email);
      setInitializedEmail(true);
    }
  }, [identity, initializedEmail]);

  async function sendEmailOtp(e: FormEvent) {
    e.preventDefault();
    const trimmed = emailInput.trim();
    if (!trimmed || emailSending) return;
    setEmailSending(true);
    setEmailError(null);
    try {
      await reauth.guard(() => api.emailStart(trimmed));
      setEmailSent(true);
      setSentEmailAddress(trimmed);
    } catch (err) {
      if (!isReauthCancelled(err)) setEmailError(humanizeError(err));
    } finally {
      setEmailSending(false);
    }
  }

  function startChangeEmail() {
    setChangingEmail(true);
    setEmailInput("");
    setEmailSent(false);
    setOtpCodeInput("");
    setEmailError(null);
  }

  function cancelChangeEmail() {
    setChangingEmail(false);
    setEmailSent(false);
    setEmailError(null);
  }

  async function verifyEmailOtp(e: FormEvent) {
    e.preventDefault();
    const trimmedCode = otpCodeInput.trim();
    if (!trimmedCode || emailVerifying) return;
    setEmailVerifying(true);
    setEmailError(null);
    try {
      await api.emailVerify(trimmedCode);
      await refresh();
      if (changingEmail) {
        // Replacing a verified address signs the other devices out.
        setChangingEmail(false);
        setSessionsVersion((v) => v + 1);
      }
      setEmailSent(false);
      setEmailInput("");
      setOtpCodeInput("");
    } catch (err) {
      setEmailError(humanizeError(err));
    } finally {
      setEmailVerifying(false);
    }
  }

  // Passkeys list
  const passkeys = useAsync(() => api.passkeyList(), []);

  // Passkey registration state
  const [passkeyNickname, setPasskeyNickname] = useState("");
  const [registeringPasskey, setRegisteringPasskey] = useState(false);
  const [passkeyError, setPasskeyError] = useState<string | null>(null);
  const [passkeyNotice, setPasskeyNotice] = useState<string | null>(null);
  const [registerDialogOpen, setRegisterDialogOpen] = useState(false);
  // Do not remove the last passkey without verified email recovery.
  const [pendingDelete, setPendingDelete] = useState<PasskeyCredential | null>(null);
  const [sessionsVersion, setSessionsVersion] = useState(0);
  const [deletingPasskey, setDeletingPasskey] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const credentials = passkeys.data?.credentials ?? [];
  const keepLastPasskey = credentials.length === 1 && !identity?.email_verified;

  const abortControllerRef = useRef<AbortController | null>(null);

  function cancelRegistration() {
    if (abortControllerRef.current) {
      abortControllerRef.current.abort();
    }
    setRegisterDialogOpen(false);
    setPasskeyNickname("");
    setPasskeyError(null);
    setPasskeyNotice(null);
    setRegisteringPasskey(false);
  }

  async function handleRegisterPasskey(e: FormEvent) {
    e.preventDefault();
    const name = passkeyNickname.trim();
    if (!name || registeringPasskey) return;
    setRegisteringPasskey(true);
    setPasskeyError(null);
    setPasskeyNotice(null);

    const controller = new AbortController();
    abortControllerRef.current = controller;

    try {
      let options;
      try {
        options = await api.passkeyRegisterBegin();
      } catch (err) {
        if (!isReauthRequired(err)) throw err;
        // The browser lets navigator.credentials.create run only right after a
        // click, which the confirmation used up: the user presses Continue again.
        if (await reauth.confirm()) setPasskeyNotice(t("reauth_done_continue"));
        return;
      }
      const publicKey: PublicKeyCredentialCreationOptions = {
        ...options,
        challenge: base64urlToBytes(options.challenge),
        user: {
          ...options.user,
          id: base64urlToBytes(options.user.id),
        },
        excludeCredentials: options.excludeCredentials?.map((cred: any) => ({
          ...cred,
          id: base64urlToBytes(cred.id),
        })),
      };

      const credential = (await navigator.credentials.create({
        publicKey,
        signal: controller.signal,
      })) as PublicKeyCredential;

      if (!credential) {
        throw clientError("passkey_no_credential");
      }

      const response = credential.response as AuthenticatorAttestationResponse;
      const attestation = {
        id: credential.id,
        rawId: bytesToBase64url(credential.rawId),
        type: credential.type,
        response: {
          clientDataJSON: bytesToBase64url(response.clientDataJSON),
          attestationObject: bytesToBase64url(response.attestationObject),
          transports: typeof response.getTransports === "function" ? response.getTransports() : [],
        },
      };

      await api.passkeyRegisterFinish(name, attestation);
      await passkeys.reload();
      setRegisterDialogOpen(false);
      setPasskeyNickname("");
    } catch (err: any) {
      const refused = err?.name === "NotAllowedError" || err?.name === "SecurityError";
      setPasskeyError(refused ? t("passkey_refused") : humanizeError(err));
    } finally {
      setRegisteringPasskey(false);
      abortControllerRef.current = null;
    }
  }

  function askDeletePasskey(cred: PasskeyCredential) {
    setDeleteError(null);
    setPendingDelete(cred);
  }

  async function confirmDeletePasskey() {
    if (!pendingDelete || deletingPasskey) return;
    setDeletingPasskey(true);
    setDeleteError(null);
    try {
      await reauth.guard(() => api.passkeyDelete(pendingDelete.id));
      setPendingDelete(null);
      // The server signed the other devices out along with the passkey.
      setSessionsVersion((v) => v + 1);
      await passkeys.reload();
    } catch (err) {
      if (isReauthCancelled(err)) return;
      // Another device may have changed the list meanwhile: refresh it. A 404
      // means the passkey is already gone, which is what was asked for.
      void passkeys.reload();
      if ((err as { code?: string }).code === "not_found") {
        setPendingDelete(null);
      } else {
        setDeleteError(humanizeError(err));
      }
    } finally {
      setDeletingPasskey(false);
    }
  }

  // On a Zero-Trust proxied session there is no local cookie to drop and /me still succeeds, so sign-out is a no-op: the org's access proxy cannot be signed out of from here.
  const [signingOut, setSigningOut] = useState(false);
  async function signOut() {
    if (signingOut) return;
    setSigningOut(true);
    try {
      await api.logout();
    } finally {
      await refresh();
    }
  }

  // Keep the verification response UUID locally because later status reads omit it.
  const [code, setCode] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [verifiedUUID, setVerifiedUUID] = useState<string | null>(null);
  const [pendingUnlink, setPendingUnlink] = useState<string | null>(null);
  const [unlinking, setUnlinking] = useState(false);
  const [unlinkError, setUnlinkError] = useState<string | null>(null);

  const links = myLinks.data?.links ?? [];
  const linked = verifiedUUID !== null || links.length > 0 || status.data?.linked === true;
  const keepLastLink =
    identity?.is_admin !== true &&
    links.length <= 1 &&
    !identity?.email_verified &&
    credentials.length === 0;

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
                <DialogDescription>
                  {pendingUnlink && t("unlink_desc", { uuid: pendingUnlink })}
                </DialogDescription>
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

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Mail className="h-4 w-4 text-primary" /> {t("email_verification")}
          </CardTitle>
        </CardHeader>
        <CardContent className="text-sm">
          {identity?.email_verified && !changingEmail ? (
            <div className="space-y-3">
              <div className="flex items-center gap-2 font-medium text-foreground">
                <CheckCircle2 className="h-4 w-4 text-emerald-500" />
                {t("email_verified")}
              </div>
              <p className="text-muted-foreground">{t("email_desc")}</p>
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
                <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
                  {identity.email}
                </code>
                <Button variant="link" size="sm" onClick={startChangeEmail} className="h-auto p-0 font-normal">
                  {t("change_email")}
                </Button>
              </div>
            </div>
          ) : (
            <ol className="space-y-4">
              <li className="flex gap-3">
                <StepBadge n={1} />
                <div className="w-full space-y-2">
                  <p className="font-medium text-foreground">{t("email_step1")}</p>
                  <p className="text-muted-foreground">{t(changingEmail ? "email_change_desc" : "email_step1_desc")}</p>
                  {!emailSent ? (
                    <form onSubmit={sendEmailOtp} className="flex gap-2 max-w-md">
                      <Input
                        type="email"
                        placeholder="user@example.com"
                        value={emailInput}
                        onChange={(e) => setEmailInput(e.target.value)}
                        disabled={emailSending}
                        required
                        className="max-w-[18rem]"
                      />
                      <Button type="submit" disabled={emailSending || !emailInput}>
                        {emailSending ? t("sending_code") : t("send_code")}
                      </Button>
                      {changingEmail && (
                        <Button type="button" variant="outline" onClick={cancelChangeEmail} disabled={emailSending}>
                          {t("common:cancel")}
                        </Button>
                      )}
                    </form>
                  ) : (
                    <div className="flex items-center gap-2 text-emerald-600 font-medium dark:text-emerald-400">
                      <CheckCircle2 className="h-4 w-4" />
                      <span>{t("email_otp_sent")} ({sentEmailAddress})</span>
                      <Button
                        variant="link"
                        size="sm"
                        onClick={() => setEmailSent(false)}
                        className="h-auto p-0 font-normal"
                      >
                        {t("change_email")}
                      </Button>
                    </div>
                  )}
                </div>
              </li>
              {emailSent && (
                <li className="flex gap-3">
                  <StepBadge n={2} />
                  <div className="w-full space-y-2">
                    <p className="font-medium text-foreground">{t("email_step2")}</p>
                    <p className="text-muted-foreground">{t("email_step2_desc")}</p>
                    <form onSubmit={verifyEmailOtp} className="flex gap-2 max-w-md">
                      <Input
                        type="text"
                        placeholder={t("otp_code_placeholder")}
                        value={otpCodeInput}
                        onChange={(e) => setOtpCodeInput(e.target.value)}
                        disabled={emailVerifying}
                        maxLength={6}
                        required
                        className="max-w-[12rem] font-mono text-center tracking-[0.2em]"
                      />
                      <Button type="submit" disabled={emailVerifying || otpCodeInput.trim().length !== 6}>
                        {emailVerifying ? t("email_verifying") : t("email_verify_btn")}
                      </Button>
                    </form>
                  </div>
                </li>
              )}
              <InlineError message={emailError} className="ml-9" />
            </ol>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex flex-row flex-wrap items-center justify-between">
          <CardTitle className="flex items-center gap-2">
            <Fingerprint className="h-4 w-4 text-primary" /> {t("passkeys")}
          </CardTitle>
          <Dialog open={registerDialogOpen} onOpenChange={(open) => {
            if (!open) {
              cancelRegistration();
            } else {
              setRegisterDialogOpen(true);
            }
          }}>
            <DialogTrigger asChild>
              <Button size="sm" variant="outline">
                <Fingerprint />
                {t("add_passkey")}
              </Button>
            </DialogTrigger>
            <DialogContent hideClose={registeringPasskey}>
              <form onSubmit={handleRegisterPasskey}>
                <DialogHeader>
                  <DialogTitle>{t("add_passkey")}</DialogTitle>
                  <DialogDescription>
                    {t("passkeys_desc")}
                  </DialogDescription>
                </DialogHeader>
                <div className="grid gap-4 py-4">
                  <div className="grid gap-2">
                    <Label htmlFor="pk-name">{t("passkey_name")}</Label>
                    <Input
                      id="pk-name"
                      placeholder={t("passkey_name_placeholder")}
                      value={passkeyNickname}
                      onChange={(e) => setPasskeyNickname(e.target.value)}
                      disabled={registeringPasskey}
                      required
                    />
                  </div>
                  {passkeyNotice && <MessageLine kind="success" message={passkeyNotice} />}
                  <InlineError message={passkeyError} />
                </div>
                <DialogFooter>
                  <Button
                    type="button"
                    variant="outline"
                    onClick={cancelRegistration}
                    disabled={registeringPasskey}
                  >
                    {t("common:cancel")}
                  </Button>
                  <Button type="submit" disabled={registeringPasskey || !passkeyNickname.trim()}>
                    {registeringPasskey ? t("registering_passkey") : t("continue_btn")}
                  </Button>
                </DialogFooter>
              </form>
            </DialogContent>
          </Dialog>
        </CardHeader>
        <CardContent className="text-sm space-y-4">
          <p className="text-muted-foreground">{t("passkeys_desc")}</p>
          {(() => {
            if (passkeys.loading && !passkeys.data) {
              return <Loading label={t("loading_passkeys")} />;
            }
            if (passkeys.error) {
              return <ErrorState error={passkeys.error} onRetry={passkeys.reload} />;
            }
            if (credentials.length === 0) {
              return <p className="text-xs text-muted-foreground py-2 italic">{t("no_passkeys")}</p>;
            }
            return (
              <>
                <ul className="border rounded-md divide-y bg-background/50">
                  {credentials.map((cred) => (
                    <li key={cred.id} className="flex items-center justify-between gap-3 p-3">
                      <div className="min-w-0 space-y-1">
                        <p className="font-medium text-foreground flex items-center gap-1.5">
                          <KeyRound className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                          <span className="truncate">{cred.name}</span>
                        </p>
                        <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
                          <span>
                            {t("created_at")}
                            {formatAbsolute(cred.created_at, i18n.language)}
                          </span>
                          <span>
                            {t("last_used")}
                            {cred.last_used_at ? formatAbsolute(cred.last_used_at, i18n.language) : t("never")}
                          </span>
                        </div>
                      </div>
                      <Button
                        size="icon"
                        variant="ghost"
                        onClick={() => askDeletePasskey(cred)}
                        disabled={keepLastPasskey}
                        aria-label={t("passkey_delete_aria", { name: cred.name })}
                        title={keepLastPasskey ? t("passkey_last_hint") : t("passkey_delete_aria", { name: cred.name })}
                        className="shrink-0 text-muted-foreground hover:text-destructive"
                      >
                        <Trash2 className="h-4 w-4" />
                      </Button>
                    </li>
                  ))}
                </ul>
                {keepLastPasskey && (
                  <p className="text-xs text-muted-foreground">{t("passkey_last_hint")}</p>
                )}
              </>
            );
          })()}
          <Dialog
            open={pendingDelete !== null}
            onOpenChange={(open) => {
              if (!open && !deletingPasskey) setPendingDelete(null);
            }}
          >
            <DialogContent hideClose={deletingPasskey}>
              <DialogHeader>
                <DialogTitle>{t("passkey_delete_title")}</DialogTitle>
                <DialogDescription>
                  {pendingDelete &&
                    t("passkey_delete_desc", {
                      name: pendingDelete.name,
                      created: formatAbsolute(pendingDelete.created_at, i18n.language),
                    })}
                </DialogDescription>
              </DialogHeader>
              {deleteError && <MessageLine kind="error" message={deleteError} />}
              <ConfirmFooter
                onCancel={() => setPendingDelete(null)}
                onConfirm={() => void confirmDeletePasskey()}
                loading={deletingPasskey}
                disabled={deletingPasskey || keepLastPasskey}
                cancelLabel={t("common:cancel")}
                confirmLabel={t("passkey_delete_confirm")}
              />
            </DialogContent>
          </Dialog>
        </CardContent>
      </Card>

      <AuthFactorsCard isOwner={identity?.role === "owner"} />

      {cfg && !cfg.nano && (
        <MigrationCard
          userId={identity?.user_id}
          hasPasskey={credentials.length > 0}
        />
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

