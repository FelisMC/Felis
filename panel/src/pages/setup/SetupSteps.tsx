import { useState, type SubmitEvent } from "react";
import { Loader2, Fingerprint } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, errorCode, humanizeError } from "@/lib/api";
import { useResendCooldown } from "@/lib/hooks";
import { isPasskeyRefusal, requestAttestation } from "@/lib/passkey";
import { InlineError } from "@/components/MessageLine";
import { ResendCodeButton } from "@/components/ResendCodeButton";

// With a mail relay, a verified email completes setup on its own, so a self-signed certificate cannot block it.
export function EmailVerifyStep({
  initialEmail,
  onVerified,
}: {
  initialEmail: string | null;
  onVerified: () => Promise<void>;
}) {
  const { t } = useTranslation("auth");
  const [email, setEmail] = useState(initialEmail ?? "");
  const [sentTo, setSentTo] = useState<string | null>(null);
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const resend = useResendCooldown();

  function requestCode(e: SubmitEvent) {
    e.preventDefault();
    void send(email.trim());
  }

  async function send(address: string) {
    if (!address || busy || resend.seconds > 0) return;
    setBusy(true);
    setError(null);
    try {
      await api.emailStart(address);
      setSentTo(address);
      setCode("");
      resend.start();
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function verify(e: SubmitEvent) {
    e.preventDefault();
    const value = code.trim();
    if (!value || busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.emailVerify(value);
      await onVerified();
    } catch (err) {
      setError(humanizeError(err));
      if (errorCode(err) === "request_outcome_unknown") await onVerified().catch(() => undefined);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-4">
      <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_verify_desc")}</p>
      {sentTo === null ? (
        <form onSubmit={requestCode} className="space-y-3">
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
          <Button type="submit" disabled={busy || resend.seconds > 0 || !email.trim()}>
            {busy ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
            {resend.seconds > 0 ? t("account:email_resend_wait", { seconds: resend.seconds }) : t("setup_send_code")}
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
          <div className="flex flex-wrap items-center gap-2">
            <Button type="submit" disabled={busy || !code.trim()}>
              {busy ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
              {t("setup_verify_submit")}
            </Button>
            <ResendCodeButton variant="ghost" seconds={resend.seconds} disabled={busy} onClick={() => void send(sentTo)} />
            <Button type="button" variant="ghost" disabled={busy} onClick={() => setSentTo(null)}>
              {t("setup_change_email")}
            </Button>
          </div>
        </form>
      )}
    </div>
  );
}

export function PasskeyStep({ role, onEnrolled }: { role: string; onEnrolled: () => Promise<void> }) {
  const { t } = useTranslation("auth");
  const refusal = role === "owner" ? "setup_passkey_refused" : "setup_passkey_refused_user";
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function enroll() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      const options = await api.passkeyRegisterBegin();
      await api.passkeyRegisterFinish(t("setup_default_passkey_name"), await requestAttestation(options));
      await onEnrolled();
    } catch (err: unknown) {
      setError(isPasskeyRefusal(err) ? t(refusal) : humanizeError(err));
      if (errorCode(err) === "request_outcome_unknown") await onEnrolled().catch(() => undefined);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-3">
      <div className="space-y-2">
        <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_passkey_desc")}</p>
        <InlineError message={error} />
      </div>
      <Button className="gap-2" onClick={enroll} disabled={busy}>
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
    </div>
  );
}
