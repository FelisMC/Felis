import { useState, type FormEvent } from "react";
import { Loader2, Mail, Fingerprint } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, clientError, humanizeError } from "@/lib/api";
import { base64urlToBytes, bytesToBase64url } from "@/lib/utils";
import { useConfig } from "@/lib/hooks";
import { InlineError } from "@/components/MessageLine";

export function EmailStep({
  initialEmail,
  onRecorded,
}: {
  initialEmail: string | null;
  onRecorded: () => Promise<void>;
}) {
  const { t } = useTranslation("auth");
  const [email, setEmail] = useState(initialEmail ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function save(e: FormEvent) {
    e.preventDefault();
    const addr = email.trim();
    if (!addr || busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.setEmail(addr);
      await onRecorded(); // advances (unmounts this step) — no need to clear busy
    } catch (err) {
      setError(humanizeError(err));
      setBusy(false);
    }
  }

  return (
    <div className="space-y-4">
      <div className="flex items-center gap-2 text-sm font-medium text-foreground">
        <Mail className="h-4 w-4 text-primary" /> {t("setup_email_step")}
      </div>
      <p className="text-sm text-muted-foreground">{t("setup_email_desc")}</p>
      <form onSubmit={save} className="space-y-3">
        <div className="space-y-2">
          <Label htmlFor="setup-email">{t("email_address")}</Label>
          <Input
            id="setup-email"
            type="email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            autoComplete="email"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            placeholder="you@example.com"
            disabled={busy}
            autoFocus
            aria-invalid={error ? true : undefined}
          />
        </div>
        <InlineError message={error} />
        <Button type="submit" className="w-full" disabled={busy || !email.trim()}>
          {busy ? (
            <>
              <Loader2 className="mr-2 h-4 w-4 animate-spin" />
              {t("saving")}
            </>
          ) : (
            t("setup_email_save")
          )}
        </Button>
      </form>
    </div>
  );
}

// With a mail relay, a verified email completes setup on its own, so a self-signed certificate cannot block it.
export function EmailVerifyStep({
  initialEmail,
  onVerified,
  onUsePasskey,
  compact = false,
}: {
  initialEmail: string | null;
  onVerified: () => Promise<void>;
  onUsePasskey?: () => void;
  compact?: boolean;
}) {
  const { t } = useTranslation("auth");
  const [email, setEmail] = useState(initialEmail ?? "");
  const [sentTo, setSentTo] = useState<string | null>(null);
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function send(e: FormEvent) {
    e.preventDefault();
    const addr = email.trim();
    if (!addr || busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.emailStart(addr);
      setSentTo(addr);
      setCode("");
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function verify(e: FormEvent) {
    e.preventDefault();
    const value = code.trim();
    if (!value || busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.emailVerify(value);
      await onVerified(); // setup completes and the page moves on
    } catch (err) {
      setError(humanizeError(err));
      setBusy(false);
    }
  }

  return (
    <div className="space-y-4">
      {!compact && (
        <div className="flex items-center gap-2 text-sm font-medium text-foreground">
          <Mail className="h-4 w-4 text-primary" /> {t("setup_verify_step")}
        </div>
      )}
      <p className={compact ? "text-xs leading-relaxed text-muted-foreground" : "text-sm text-muted-foreground"}>
        {t("setup_verify_desc")}
      </p>
      {sentTo === null ? (
        <form onSubmit={send} className="space-y-3">
          <div className="space-y-2">
            <Label htmlFor="setup-verify-email">{t("email_address")}</Label>
            <Input
              id="setup-verify-email"
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              autoComplete="email"
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              placeholder="you@example.com"
              disabled={busy}
              autoFocus
              aria-invalid={error ? true : undefined}
            />
          </div>
          <InlineError message={error} />
          <Button type="submit" className={compact ? undefined : "w-full"} disabled={busy || !email.trim()}>
            {busy ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
            {t("setup_send_code")}
          </Button>
        </form>
      ) : (
        <form onSubmit={verify} className="space-y-3">
          <p className="text-sm text-muted-foreground">{t("setup_code_sent", { email: sentTo })}</p>
          <div className="space-y-2">
            <Label htmlFor="setup-verify-code">{t("setup_code_label")}</Label>
            <Input
              id="setup-verify-code"
              inputMode="numeric"
              autoComplete="one-time-code"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              disabled={busy}
              autoFocus
              aria-invalid={error ? true : undefined}
            />
          </div>
          <InlineError message={error} />
          <Button type="submit" className={compact ? undefined : "w-full"} disabled={busy || !code.trim()}>
            {busy ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
            {t("setup_verify_submit")}
          </Button>
          <Button type="button" variant="ghost" className={compact ? undefined : "w-full"} disabled={busy} onClick={() => setSentTo(null)}>
            {t("setup_change_email")}
          </Button>
        </form>
      )}
      {!compact && onUsePasskey && (
        <Button type="button" variant="link" className="w-full" disabled={busy} onClick={onUsePasskey}>
          {t("setup_use_passkey")}
        </Button>
      )}
    </div>
  );
}

function passkeyRefusalKey(hasEmailFallback: boolean, nano: boolean): string {
  if (hasEmailFallback) return "setup_passkey_refused_mail";
  if (nano) return "setup_passkey_refused_nano";
  return "setup_passkey_refused";
}

// The setup lock lifts after passkey enrollment; onUseEmail offers the email code instead when mail works.
export function PasskeyStep({
  onEnrolled,
  onUseEmail,
  compact = false,
}: {
  onEnrolled: () => Promise<void>;
  onUseEmail?: () => void;
  compact?: boolean;
}) {
  const { t } = useTranslation("auth");
  const nano = Boolean(useConfig()?.nano);
  const refusal = passkeyRefusalKey(Boolean(onUseEmail), nano);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function enroll() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      const options = await api.passkeyRegisterBegin();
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
          transports:
            typeof response.getTransports === "function" ? response.getTransports() : [],
        },
      };

      await api.passkeyRegisterFinish(t("setup_default_passkey_name"), attestation);
      await onEnrolled();
    } catch (err: any) {
      // Chromium refuses passkeys on pages whose certificate it does not trust and reports it like a cancel.
      const refused = err?.name === "NotAllowedError" || err?.name === "SecurityError";
      setError(refused ? t(refusal) : humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  const descKey = onUseEmail ? "setup_passkey_desc_optional" : "setup_passkey_desc";

  return (
    <div className={compact ? "flex flex-1 flex-col justify-between gap-3" : "space-y-4"}>
      <div className="space-y-2">
        {!compact && (
          <div className="flex items-center gap-2 text-sm font-medium text-foreground">
            <Fingerprint className="h-4 w-4 text-primary" /> {t("setup_passkey_step")}
          </div>
        )}
        <p className={compact ? "text-xs leading-relaxed text-muted-foreground" : "text-sm text-muted-foreground"}>
          {t(descKey)}
        </p>
        <InlineError message={error} />
      </div>
      <div className="space-y-2">
      <Button className={compact ? "gap-2" : "w-full gap-2"} onClick={enroll} disabled={busy}>
        {busy ? (
          <>
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("setup_registering")}
          </>
        ) : (
          <>
            <Fingerprint className="h-4 w-4" />
            {t("setup_create_passkey")}
          </>
        )}
      </Button>
      {onUseEmail && (
        <Button type="button" variant="link" className="w-full" disabled={busy} onClick={onUseEmail}>
          {t("setup_use_email")}
        </Button>
      )}
      </div>
    </div>
  );
}
