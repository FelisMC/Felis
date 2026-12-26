import { useEffect, useState, type SubmitEvent } from "react";
import { CheckCircle2, Mail } from "lucide-react";
import { useTranslation } from "react-i18next";
import { InlineError } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { api, humanizeError } from "@/lib/api";
import { cn } from "@/lib/utils";
import { StepBadge } from "./MinecraftLinkCards";

interface EmailIdentity {
  email?: string;
  email_verified?: boolean;
}

export function EmailCard({
  identity,
  mailAvailable,
  onVerified,
  onSessionsInvalidated,
}: {
  identity: EmailIdentity | null;
  /** Whether this host can send email codes. */
  mailAvailable: boolean;
  onVerified: (email: string) => Promise<void>;
  onSessionsInvalidated: () => void;
}) {
  const { t } = useTranslation("account");
  const [emailInput, setEmailInput] = useState("");
  const [otpCodeInput, setOtpCodeInput] = useState("");
  const [emailSending, setEmailSending] = useState(false);
  const [emailVerifying, setEmailVerifying] = useState(false);
  const [emailError, setEmailError] = useState<string | null>(null);
  const [emailSent, setEmailSent] = useState(false);
  const [sentEmailAddress, setSentEmailAddress] = useState("");
  const [initializedEmail, setInitializedEmail] = useState(false);
  const [changingEmail, setChangingEmail] = useState(false);
  const verified = !!identity?.email_verified && !changingEmail;

  useEffect(() => {
    if (identity?.email && !initializedEmail) {
      setEmailInput(identity.email);
      setInitializedEmail(true);
    }
  }, [identity, initializedEmail]);

  async function sendEmailOtp(e: SubmitEvent) {
    e.preventDefault();
    const trimmed = emailInput.trim();
    if (!trimmed || emailSending) return;
    setEmailSending(true);
    setEmailError(null);
    try {
      await api.emailStart(trimmed);
      setEmailSent(true);
      setSentEmailAddress(trimmed);
    } catch (err) {
      setEmailError(humanizeError(err));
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

  async function verifyEmailOtp(e: SubmitEvent) {
    e.preventDefault();
    const trimmedCode = otpCodeInput.trim();
    if (!trimmedCode || emailVerifying) return;
    setEmailVerifying(true);
    setEmailError(null);
    try {
      const { email } = await api.emailVerify(trimmedCode);
      await onVerified(email);
      if (changingEmail) {
        // Replacing a verified address signs the other devices out.
        setChangingEmail(false);
        onSessionsInvalidated();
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

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Mail className="h-4 w-4 text-primary" /> {t("email_verification")}
        </CardTitle>
      </CardHeader>
      <CardContent className="text-sm">
        {verified && (
          <div className="space-y-3">
            <div className="flex items-center gap-2 font-medium text-foreground">
              <CheckCircle2 className="h-4 w-4 text-emerald-500" />
              {t("email_verified")}
            </div>
            <p className="text-muted-foreground">{t("email_desc")}</p>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
              <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
                {identity?.email}
              </code>
              {mailAvailable && (
                <Button variant="link" size="sm" onClick={startChangeEmail} className="h-auto p-0 font-normal">
                  {t("change_email")}
                </Button>
              )}
            </div>
          </div>
        )}
        {!mailAvailable && <p className={cn("text-muted-foreground", verified && "mt-3")}>{t("email_mail_unavailable")}</p>}
        {!verified && mailAvailable && (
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
                    <Button variant="link" size="sm" onClick={() => setEmailSent(false)} className="h-auto p-0 font-normal">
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
                      className="max-w-48 font-mono text-center tracking-[0.2em]"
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
  );
}
