import type { SubmitEvent } from "react";
import { Fingerprint, Gamepad2, KeyRound, Loader2, Mail, ShieldCheck, Smartphone, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { cn } from "@/lib/utils";

export type LoginSecondaryTab = "bind" | "op" | "totp" | "password";

function OrDivider() {
  const { t } = useTranslation("auth");
  return (
    <div className="relative">
      <div className="absolute inset-0 flex items-center">
        <div className="w-full border-t border-muted" />
      </div>
      <div className="relative flex justify-center text-[10px] uppercase">
        <span className="bg-card px-2 text-muted-foreground font-semibold tracking-wider">{t("or_divider")}</span>
      </div>
    </div>
  );
}

export function LoginMainPanel({
  isOpHost,
  passwordEnabled,
  emailEnabled,
  passkeyEnabled,
  totpEnabled,
  email,
  onEmailChange,
  otpCode,
  onOtpCodeChange,
  otpSent,
  countdown,
  submitting,
  error,
  onSendOtp,
  onChangeEmail,
  onEmailSubmit,
  onPasskeyLogin,
  onSwitchTab,
}: {
  isOpHost: boolean;
  passwordEnabled: boolean;
  emailEnabled: boolean;
  passkeyEnabled: boolean;
  totpEnabled: boolean;
  email: string;
  onEmailChange: (value: string) => void;
  otpCode: string;
  onOtpCodeChange: (value: string) => void;
  otpSent: boolean;
  countdown: number;
  submitting: boolean;
  error: string | null;
  onSendOtp: () => void;
  onChangeEmail: () => void;
  onEmailSubmit: (e: SubmitEvent) => void;
  onPasskeyLogin: () => void;
  onSwitchTab: (tab: LoginSecondaryTab) => void;
}) {
  const { t } = useTranslation("auth");

  function otpButtonContent() {
    if (submitting && !otpSent) {
      return (
        <>
          <Loader2 className="animate-spin" />
          {t("sending_otp")}
        </>
      );
    }
    if (countdown > 0) return `${countdown}${t("resend_in")}`;
    return t("send_otp");
  }

  const methods: { show: boolean; icon: LucideIcon; label: string; onClick: () => void; muted?: boolean }[] = [
    { show: !isOpHost && passkeyEnabled, icon: Fingerprint, label: t("passkey_btn"), onClick: onPasskeyLogin },
    { show: totpEnabled, icon: Smartphone, label: t("totp_login_toggle"), onClick: () => onSwitchTab("totp") },
    { show: passwordEnabled, icon: KeyRound, label: t("password_login_toggle"), onClick: () => onSwitchTab("password") },
    { show: !isOpHost, icon: Gamepad2, label: t("tab_bind_btn"), onClick: () => onSwitchTab("bind") },
    { show: isOpHost && emailEnabled, icon: ShieldCheck, label: t("tab_op_btn"), onClick: () => onSwitchTab("op"), muted: true },
  ];

  return (
    <div className="space-y-4">
      {isOpHost && passkeyEnabled && (
        <div className="space-y-3">
          <Button
            type="button"
            className="w-full justify-center gap-2 font-medium"
            onClick={onPasskeyLogin}
            disabled={submitting}
          >
            <Fingerprint />
            {t("passkey_btn")}
          </Button>
          <p className="text-xs leading-relaxed text-muted-foreground">
            {t(emailEnabled ? "op_methods_hint" : "op_methods_hint_no_email")}
          </p>
          <OrDivider />
        </div>
      )}

      {emailEnabled && (
        <form onSubmit={onEmailSubmit} className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="email">{t("email_address")}</Label>
            <div className="flex gap-2">
              <Input
                id="email"
                type="email"
                placeholder={t("email_placeholder")}
                value={email}
                onChange={(e) => onEmailChange(e.target.value)}
                autoComplete="email webauthn"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                autoFocus
                disabled={submitting || otpSent}
                aria-invalid={error ? true : undefined}
                className="flex-1"
              />
              <Button
                type="button"
                variant="outline"
                onClick={onSendOtp}
                disabled={submitting || !email.trim() || countdown > 0}
                className="shrink-0 font-normal"
              >
                {otpButtonContent()}
              </Button>
            </div>
            {otpSent && (
              <div className="mt-1 flex items-start justify-between gap-2">
                <div className="space-y-1 text-[11px] leading-normal text-muted-foreground">
                  <p>{t("otp_sent")}</p>
                  {!isOpHost && <p>{t("otp_sent_first_time")}</p>}
                </div>
                <Button variant="link" size="sm" className="h-auto shrink-0 p-0" onClick={onChangeEmail} disabled={submitting}>
                  {t("setup_change_email")}
                </Button>
              </div>
            )}
          </div>

          {otpSent && (
            <div className="space-y-2">
              <Label htmlFor="otpCode">{t("otp_code")}</Label>
              <Input
                id="otpCode"
                placeholder={t("otp_placeholder")}
                value={otpCode}
                onChange={(e) => onOtpCodeChange(e.target.value)}
                autoComplete="one-time-code"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                autoFocus
                disabled={submitting}
                aria-invalid={error ? true : undefined}
              />
            </div>
          )}

          <InlineError message={error} />

          {otpSent && (
            <Button type="submit" className="w-full" disabled={submitting || !otpCode.trim()}>
              {submitting ? (
                <>
                  <Loader2 className="animate-spin" />
                  {t("signing_in")}
                </>
              ) : (
                <>
                  <Mail />
                  {t("otp_btn")}
                </>
              )}
            </Button>
          )}
        </form>
      )}

      {emailEnabled && <OrDivider />}

      {!emailEnabled && <InlineError message={error} />}

      <div className="space-y-2">
        {methods.filter((m) => m.show).map(({ icon: Icon, label, onClick, muted }) => (
          <Button
            key={label}
            type="button"
            variant="outline"
            className="w-full justify-center gap-2 font-medium"
            onClick={onClick}
            disabled={submitting}
          >
            <Icon className={muted ? "text-muted-foreground" : "text-primary"} />
            {label}
          </Button>
        ))}
      </div>
      {!isOpHost && emailEnabled && (
        <div className="pt-1 text-center">
          <button
            type="button"
            onClick={() => onSwitchTab("op")}
            disabled={submitting}
            className={cn(
              "inline-flex items-center gap-1.5 text-xs text-muted-foreground underline-offset-4 transition-colors",
              "hover:text-foreground hover:underline disabled:pointer-events-none disabled:opacity-50",
            )}
          >
            <ShieldCheck className="h-3.5 w-3.5" aria-hidden="true" />
            {t("tab_op_btn")}
          </button>
        </div>
      )}
    </div>
  );
}
