import type { FormEvent } from "react";
import { KeyRound, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { CopyAddress } from "@/components/CopyAddress";
import { InlineError } from "@/components/MessageLine";

export function LoginTOTPForm({
  email,
  onEmailChange,
  totpCode,
  onTotpCodeChange,
  submitting,
  error,
  onSubmit,
  onBack,
}: {
  email: string;
  onEmailChange: (value: string) => void;
  totpCode: string;
  onTotpCodeChange: (value: string) => void;
  submitting: boolean;
  error: string | null;
  onSubmit: (e: FormEvent) => void;
  onBack: () => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <form onSubmit={onSubmit} className="space-y-4">
      <div className="space-y-2">
        <Label htmlFor="totp-account">{t("totp_login_identifier")}</Label>
        <Input
          id="totp-account"
          value={email}
          onChange={(e) => onEmailChange(e.target.value)}
          placeholder="owner"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          autoFocus
          disabled={submitting}
        />
      </div>
      <div className="space-y-2">
        <Label htmlFor="totp-code">{t("totp_login_code")}</Label>
        <Input
          id="totp-code"
          inputMode="numeric"
          autoComplete="one-time-code"
          placeholder="123456"
          value={totpCode}
          onChange={(e) => onTotpCodeChange(e.target.value)}
          disabled={submitting}
        />
      </div>
      <InlineError message={error} />
      <Button type="submit" className="w-full" disabled={submitting || !email.trim() || !totpCode.trim()}>
        {submitting && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
        {t("totp_login_submit")}
      </Button>
      <Button type="button" variant="ghost" className="w-full" disabled={submitting} onClick={onBack}>
        {t("back_to_login")}
      </Button>
    </form>
  );
}

export function LoginPasswordForm({
  email,
  onEmailChange,
  ownerPassword,
  onOwnerPasswordChange,
  submitting,
  error,
  onSubmit,
  onBack,
}: {
  email: string;
  onEmailChange: (value: string) => void;
  ownerPassword: string;
  onOwnerPasswordChange: (value: string) => void;
  submitting: boolean;
  error: string | null;
  onSubmit: (e: FormEvent) => void;
  onBack: () => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <form onSubmit={onSubmit} className="space-y-4">
      <div className="space-y-2">
        <Label htmlFor="pw-account">{t("totp_login_identifier")}</Label>
        <Input
          id="pw-account"
          value={email}
          onChange={(e) => onEmailChange(e.target.value)}
          placeholder="owner"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          autoFocus
          disabled={submitting}
        />
      </div>
      <div className="space-y-2">
        <Label htmlFor="pw-secret">{t("password_login_input")}</Label>
        <Input
          id="pw-secret"
          type="password"
          autoComplete="current-password"
          value={ownerPassword}
          onChange={(e) => onOwnerPasswordChange(e.target.value)}
          disabled={submitting}
        />
      </div>
      <InlineError message={error} />
      <Button type="submit" variant="destructive" className="w-full" disabled={submitting || !email.trim() || !ownerPassword}>
        {submitting && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
        {t("password_login_submit")}
      </Button>
      <Button type="button" variant="ghost" className="w-full" disabled={submitting} onClick={onBack}>
        {t("back_to_login")}
      </Button>
    </form>
  );
}

export function LoginBindForm({
  bindCode,
  onBindCodeChange,
  joinAddr,
  submitting,
  error,
  onSubmit,
  onBack,
}: {
  bindCode: string;
  onBindCodeChange: (value: string) => void;
  joinAddr: string;
  submitting: boolean;
  error: string | null;
  onSubmit: (e: FormEvent) => void;
  onBack: () => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <form onSubmit={onSubmit} className="space-y-4">
      <div className="space-y-2">
        <Label htmlFor="bindCode">{t("bind_code")}</Label>
        <Input
          id="bindCode"
          placeholder={t("bind_code_placeholder")}
          value={bindCode}
          onChange={(e) => onBindCodeChange(e.target.value)}
          autoCapitalize="characters"
          autoCorrect="off"
          spellCheck={false}
          autoFocus
          disabled={submitting}
          aria-invalid={error ? true : undefined}
        />
        <p className="text-[11px] text-muted-foreground/80 mt-1 leading-normal">
          {t(joinAddr ? "bind_hint" : "bind_hint_no_address")}
        </p>
        {joinAddr && <CopyAddress address={joinAddr} />}
      </div>
      <InlineError message={error} />
      <Button type="submit" className="w-full" disabled={submitting || !bindCode.trim()}>
        {submitting ? (
          <>
            <Loader2 className="mr-2 h-4 w-4 animate-spin" />
            {t("binding")}
          </>
        ) : (
          <>
            <KeyRound className="mr-2 h-4 w-4" />
            {t("bind_btn")}
          </>
        )}
      </Button>

      <div className="mt-4 text-center">
        <button
          type="button"
          onClick={onBack}
          className="text-xs text-muted-foreground hover:text-primary transition-colors inline-flex items-center gap-1 font-medium"
        >
          <span>←</span>
          <span>{t("back_to_login")}</span>
        </button>
      </div>
    </form>
  );
}
