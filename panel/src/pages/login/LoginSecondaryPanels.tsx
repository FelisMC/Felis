import type { SubmitEvent } from "react";
import { KeyRound, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { CopyAddress } from "@/components/CopyAddress";
import { InlineError } from "@/components/MessageLine";

function AccountField({ id, value, onChange, disabled }: {
  id: string;
  value: string;
  onChange: (value: string) => void;
  disabled: boolean;
}) {
  const { t } = useTranslation("auth");
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{t("totp_login_identifier")}</Label>
      <Input
        id={id}
        name="username"
        autoComplete="username"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={t("account_placeholder")}
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        autoFocus
        disabled={disabled}
      />
    </div>
  );
}

function SubmitAndBack({ error, label, submitting, ready, onBack }: {
  error: string | null;
  label: string;
  submitting: boolean;
  ready: boolean;
  onBack: () => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <>
      <InlineError message={error} />
      <Button type="submit" className="w-full" loading={submitting} disabled={!ready}>
        {label}
      </Button>
      <Button type="button" variant="ghost" className="w-full" disabled={submitting} onClick={onBack}>
        {t("back_to_login")}
      </Button>
    </>
  );
}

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
  onSubmit: (e: SubmitEvent) => void;
  onBack: () => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <form onSubmit={onSubmit} className="space-y-4">
      <AccountField id="totp-account" value={email} onChange={onEmailChange} disabled={submitting} />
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
      <SubmitAndBack
        error={error}
        label={t("totp_login_submit")}
        submitting={submitting}
        ready={email.trim() !== "" && totpCode.trim() !== ""}
        onBack={onBack}
      />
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
  onSubmit: (e: SubmitEvent) => void;
  onBack: () => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <form onSubmit={onSubmit} className="space-y-4">
      <AccountField id="pw-account" value={email} onChange={onEmailChange} disabled={submitting} />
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
        <p className="text-[11px] leading-normal text-muted-foreground">{t("password_login_owner_only")}</p>
      </div>
      <SubmitAndBack
        error={error}
        label={t("password_login_submit")}
        submitting={submitting}
        ready={email.trim() !== "" && ownerPassword !== ""}
        onBack={onBack}
      />
    </form>
  );
}

export function BindLinkedNotice({ onBack }: { onBack: () => void }) {
  const { t } = useTranslation("auth");
  return (
    <div className="space-y-4">
      <Callout tone="success">
        <p className="font-medium">{t("bind_linked_title")}</p>
        <p>{t("bind_linked_body")}</p>
      </Callout>
      <Button type="button" variant="ghost" className="w-full" onClick={onBack}>
        {t("back_to_login")}
      </Button>
    </div>
  );
}

export function LoginBindForm({
  bindCode,
  onBindCodeChange,
  joinAddr,
  teamMode,
  submitting,
  error,
  onNotStaff,
  onSubmit,
  onBack,
}: {
  bindCode: string;
  onBindCodeChange: (value: string) => void;
  joinAddr: string;
  teamMode: boolean;
  submitting: boolean;
  error: string | null;
  onNotStaff?: () => void;
  onSubmit: (e: SubmitEvent) => void;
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
        {joinAddr && <CopyAddress address={joinAddr} className="flex" />}
        {teamMode && <p className="text-[11px] leading-normal text-muted-foreground/80">{t("bind_team_hint")}</p>}
        <p className="text-[11px] leading-normal text-muted-foreground/80">{t("bind_staff_hint")}</p>
      </div>
      <InlineError message={error} />
      {onNotStaff && (
        <Button type="button" variant="outline" className="w-full" disabled={submitting} onClick={onNotStaff}>
          {t("bind_not_staff")}
        </Button>
      )}
      <Button type="submit" className="w-full" disabled={submitting || !bindCode.trim()}>
        {submitting ? <Loader2 className="animate-spin" /> : <KeyRound />}
        {t(submitting ? "binding" : "bind_btn")}
      </Button>

      <Button type="button" variant="ghost" className="w-full" disabled={submitting} onClick={onBack}>
        {t("back_to_login")}
      </Button>
    </form>
  );
}
