import type { FormEvent } from "react";
import { Fingerprint, KeyRound, Loader2, Mail, ShieldCheck, Smartphone } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { cn } from "@/lib/utils";

export type LoginSecondaryTab = "bind" | "op" | "totp" | "password";

export function LoginMainPanel({
  isOpHost,
  teamMode,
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
  onEmailSubmit,
  onPasskeyLogin,
  onSwitchTab,
}: {
  isOpHost: boolean;
  teamMode: boolean;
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
  onEmailSubmit: (e: FormEvent) => void;
  onPasskeyLogin: () => void;
  onSwitchTab: (tab: LoginSecondaryTab) => void;
}) {
  const { t } = useTranslation("auth");

  function otpButtonContent() {
    if (submitting && !otpSent) {
      return (
        <>
          <Loader2 className="mr-1 h-3 w-3 animate-spin" />
          {t("sending_otp")}
        </>
      );
    }
    if (countdown > 0) return `${countdown}${t("resend_in")}`;
    return t("send_otp");
  }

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
            <Fingerprint className="h-4 w-4" />
            {t("passkey_btn")}
          </Button>
          <p className="text-xs leading-relaxed text-muted-foreground">{t("op_methods_hint")}</p>
          <div className="relative my-2">
            <div className="absolute inset-0 flex items-center">
              <div className="w-full border-t border-muted" />
            </div>
            <div className="relative flex justify-center text-[10px] uppercase">
              <span className="bg-card px-2 text-muted-foreground font-semibold tracking-wider">
                {t("or_divider")}
              </span>
            </div>
          </div>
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
              <p className="text-[11px] text-emerald-600 dark:text-emerald-400 mt-1 leading-normal">
                {t("otp_sent")}
              </p>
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
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  {t("signing_in")}
                </>
              ) : (
                <>
                  <Mail className="mr-2 h-4 w-4" />
                  {t("otp_btn")}
                </>
              )}
            </Button>
          )}
        </form>
      )}

      {emailEnabled && (
        <div className="relative my-2">
          <div className="absolute inset-0 flex items-center">
            <div className="w-full border-t border-muted" />
          </div>
          <div className="relative flex justify-center text-[10px] uppercase">
            <span className="bg-card px-2 text-muted-foreground font-semibold tracking-wider">
              {t("or_divider")}
            </span>
          </div>
        </div>
      )}

      {!emailEnabled && <InlineError message={error} />}

      <div className="space-y-2">
        {!isOpHost && passkeyEnabled && (
          <Button
            type="button"
            variant="outline"
            className="w-full justify-center gap-2 font-medium"
            onClick={onPasskeyLogin}
            disabled={submitting}
          >
            <Fingerprint className="h-4 w-4 text-primary" />
            {t("passkey_btn")}
          </Button>
        )}
        {totpEnabled && (
          <Button
            type="button"
            variant="outline"
            className="w-full justify-center gap-2 font-medium"
            onClick={() => onSwitchTab("totp")}
            disabled={submitting}
          >
            <Smartphone className="h-4 w-4 text-primary" />
            {t("totp_login_toggle")}
          </Button>
        )}
        {passwordEnabled && (
          <Button
            type="button"
            variant="outline"
            className="w-full justify-center gap-2 border-destructive/40 font-medium text-destructive hover:bg-destructive/10"
            onClick={() => onSwitchTab("password")}
            disabled={submitting}
          >
            <KeyRound className="h-4 w-4" />
            {t("password_login_toggle")}
          </Button>
        )}
        {!isOpHost && !teamMode && (
          <Button
            type="button"
            variant="outline"
            className="w-full justify-center gap-2 font-medium"
            onClick={() => onSwitchTab("bind")}
            disabled={submitting}
          >
            <KeyRound className="h-4 w-4 text-muted-foreground" />
            {t("tab_bind_btn")}
          </Button>
        )}
        {isOpHost && emailEnabled && (
          <Button
            type="button"
            variant="outline"
            className="w-full justify-center gap-2 font-medium"
            onClick={() => onSwitchTab("op")}
            disabled={submitting}
          >
            <ShieldCheck className="h-4 w-4 text-muted-foreground" />
            {t("tab_op_btn")}
          </Button>
        )}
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
