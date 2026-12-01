import { useState, type FormEvent } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Copy,
  Fingerprint,
  KeyRound,
  Loader2,
  Mail,
  ShieldAlert,
  Smartphone,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { api, humanizeError, type SetupState } from "@/lib/api";
import { cn } from "@/lib/utils";
import { TotpQrButton } from "@/components/TotpQrButton";
import { EmailVerifyStep, PasskeyStep } from "./SetupSteps";

function TOTPEnrollBox({ onEnrolled }: { onEnrolled: () => Promise<void> }) {
  const { t } = useTranslation("auth");
  const [pending, setPending] = useState<{ secret: string; otpauth_uri: string } | null>(null);
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function begin() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      const data = await api.totpEnrollBegin();
      setPending({ secret: data.secret, otpauth_uri: data.otpauth_uri });
      setCode("");
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function finish(e: FormEvent) {
    e.preventDefault();
    if (!code.trim() || busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.totpEnrollFinish(code.trim());
      setPending(null);
      setCode("");
      await onEnrolled();
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  function copySecret() {
    if (!pending) return;
    void navigator.clipboard?.writeText(pending.secret);
    setCopied(true);
    setTimeout(() => setCopied(false), 1800);
  }

  return (
    <div className="flex h-full flex-col justify-between gap-3 rounded-lg border border-border p-4">
      <div className="space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-sm font-medium">
            <Smartphone className="h-4 w-4 text-primary" aria-hidden="true" />
            {t("setup_totp_title")}
          </div>
          <Badge variant="muted">{t("setup_totp_badge")}</Badge>
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_totp_desc")}</p>
      </div>

      {!pending ? (
        <div className="space-y-2">
          <InlineError message={error} />
          <Button type="button" variant="outline" className="w-full" disabled={busy} onClick={() => void begin()}>
            {busy && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("setup_totp_begin")}
          </Button>
        </div>
      ) : (
        <form onSubmit={finish} className="space-y-3">
          <div className="space-y-1.5 rounded-md bg-muted/60 p-3">
            <p className="text-xs font-medium text-foreground">{t("setup_totp_secret_label")}</p>
            <div className="flex flex-wrap items-center gap-2">
              <code className="min-w-0 flex-1 break-all rounded bg-background px-2 py-1 font-mono text-xs">{pending.secret}</code>
              <TotpQrButton uri={pending.otpauth_uri} secret={pending.secret} />
              <Button type="button" variant="outline" size="sm" onClick={copySecret}>
                <Copy className="mr-1 h-3.5 w-3.5" />
                {copied ? t("setup_totp_copied") : t("setup_totp_copy")}
              </Button>
            </div>
            <p className="break-all font-mono text-[11px] text-muted-foreground">{pending.otpauth_uri}</p>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-totp-code">{t("setup_totp_code_label")}</Label>
            <Input
              id="setup-totp-code"
              inputMode="numeric"
              autoComplete="one-time-code"
              placeholder="123456"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              disabled={busy}
            />
          </div>
          <InlineError message={error} />
          <Button type="submit" className="w-full" disabled={busy || !code.trim()}>
            {busy && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("setup_totp_verify")}
          </Button>
        </form>
      )}
    </div>
  );
}

function HighRiskPasswordBox({
  enabled,
  canDisable,
  onChanged,
}: {
  enabled: boolean;
  canDisable: boolean;
  onChanged: () => Promise<void>;
}) {
  const { t } = useTranslation("auth");
  const [open, setOpen] = useState(false);
  const [ack, setAck] = useState(false);
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function enable(e: FormEvent) {
    e.preventDefault();
    if (busy || !ack || password.length < 12 || password !== confirm) return;
    setBusy(true);
    setError(null);
    try {
      await api.ownerPasswordSet(password, true);
      setPassword("");
      setConfirm("");
      setAck(false);
      setOpen(false);
      await onChanged();
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function disable() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.ownerPasswordDisable();
      await onChanged();
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  if (enabled) {
    return (
      <div className="space-y-3 rounded-lg border border-destructive/50 bg-destructive/5 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-sm font-medium text-destructive">
            <ShieldAlert className="h-4 w-4" aria-hidden="true" />
            {t("setup_password_enabled_title")}
          </div>
          <Badge variant="destructive">{t("setup_password_high_risk")}</Badge>
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_password_enabled_desc")}</p>
        {canDisable && (
          <Button type="button" variant="destructive" size="sm" disabled={busy} onClick={() => void disable()}>
            {busy && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />}
            {t("setup_password_disable")}
          </Button>
        )}
        <InlineError message={error} />
      </div>
    );
  }

  return (
    <div className="rounded-lg border border-destructive/30 px-4 py-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <KeyRound className="h-4 w-4 shrink-0 text-destructive" aria-hidden="true" />
            <span className="text-sm font-medium text-foreground">{t("setup_password_title")}</span>
            <Badge variant="destructive" className="text-[10px]">
              {t("setup_password_not_recommended")}
            </Badge>
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_password_collapsed_desc")}</p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="shrink-0 border-destructive/40 text-destructive hover:bg-destructive/10"
          onClick={() => setOpen((prev) => !prev)}
        >
          <AlertTriangle className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
          {t("setup_password_expand")}
          {open ? <ChevronUp className="ml-1 h-3.5 w-3.5" /> : <ChevronDown className="ml-1 h-3.5 w-3.5" />}
        </Button>
      </div>

      {open && (
        <form onSubmit={enable} className="mt-3 space-y-3 border-t border-destructive/20 pt-3">
          <div role="alert" className="space-y-1 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive">
            <p className="font-medium">{t("setup_password_warn_1")}</p>
            <p>{t("setup_password_warn_2")}</p>
            <p>{t("setup_password_warn_3")}</p>
          </div>
          <label className="flex items-start gap-2.5 text-xs leading-relaxed text-foreground">
            <Checkbox checked={ack} onChange={(e) => setAck(e.target.checked)} />
            <span>{t("setup_password_ack")}</span>
          </label>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Label htmlFor="setup-owner-password">{t("setup_password_input")}</Label>
              <Input
                id="setup-owner-password"
                type="password"
                autoComplete="new-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                disabled={busy}
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="setup-owner-password-confirm">{t("setup_password_confirm")}</Label>
              <Input
                id="setup-owner-password-confirm"
                type="password"
                autoComplete="new-password"
                value={confirm}
                onChange={(e) => setConfirm(e.target.value)}
                disabled={busy}
              />
            </div>
          </div>
          <p className="text-xs text-muted-foreground">{t("setup_password_policy")}</p>
          {confirm !== "" && password !== confirm && <InlineError message={t("setup_password_mismatch")} />}
          <InlineError message={error} />
          <div className="flex flex-wrap gap-2">
            <Button type="submit" variant="destructive" size="sm" disabled={busy || !ack || password.length < 12 || password !== confirm}>
              {busy && <Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />}
              {t("setup_password_submit")}
            </Button>
            <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => setOpen(false)}>
              {t("common:cancel")}
            </Button>
          </div>
        </form>
      )}
    </div>
  );
}

export function SetupAuthCard({
  state,
  onUpdated,
}: {
  state: SetupState;
  onUpdated: () => Promise<void>;
}) {
  const { t } = useTranslation("auth");
  const hasOtherFactor = state.has_passkey || Boolean(state.has_totp) || state.email_verified;
  const primaryGridCols = state.mail_available ? "lg:grid-cols-3" : "lg:grid-cols-2";

  return (
    <Card>
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-2">
        <CardTitle className="flex items-center gap-2">
          <Fingerprint className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("setup_auth_card_title")}
        </CardTitle>
        <Badge variant={state.setup_required ? "muted" : "default"}>
          {state.setup_required ? t("setup_auth_pending") : t("setup_auth_ready")}
        </Badge>
      </CardHeader>
      <CardContent className="space-y-4">
        <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_auth_card_desc")}</p>
        {!state.setup_required && (
          <MessageLine kind="success" message={t("setup_auth_ready_hint")} />
        )}

        <div className={cn("grid gap-4", primaryGridCols)}>
          <div className="flex h-full flex-col justify-between gap-3 rounded-lg border border-border p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="flex items-center gap-2 text-sm font-medium">
                <Fingerprint className="h-4 w-4 text-primary" aria-hidden="true" />
                {t("setup_passkey_option")}
              </span>
              <Badge variant={state.has_passkey ? "default" : "muted"}>
                {state.has_passkey ? t("setup_factor_bound") : t("setup_factor_recommended")}
              </Badge>
            </div>
            {state.has_passkey ? (
              <p className="flex items-center gap-1.5 text-xs text-primary">
                <CheckCircle2 className="h-3.5 w-3.5" />
                {t("setup_passkey_bound_desc")}
              </p>
            ) : (
              <PasskeyStep onEnrolled={onUpdated} compact />
            )}
          </div>

          {state.totp_available !== false && (
            state.has_totp ? (
              <div className="flex h-full flex-col justify-between gap-3 rounded-lg border border-border p-4 text-sm">
                <div className="flex items-center justify-between gap-2">
                  <span className="flex items-center gap-2 font-medium">
                    <Smartphone className="h-4 w-4 text-primary" />
                    {t("setup_totp_title")}
                  </span>
                  <Badge>{t("setup_factor_bound")}</Badge>
                </div>
                <p className="text-xs text-muted-foreground">{t("setup_totp_desc")}</p>
              </div>
            ) : (
              <TOTPEnrollBox onEnrolled={onUpdated} />
            )
          )}

          {state.mail_available && (
            <div className="flex h-full flex-col justify-between gap-3 rounded-lg border border-border p-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="flex items-center gap-2 text-sm font-medium">
                  <Mail className="h-4 w-4 text-primary" />
                  {t("setup_email_option")}
                </span>
                <Badge variant={state.email_verified ? "default" : "muted"}>
                  {state.email_verified ? t("setup_factor_bound") : t("setup_factor_optional")}
                </Badge>
              </div>
              {state.email_verified ? (
                <p className="flex items-center gap-1.5 text-xs text-primary">
                  <CheckCircle2 className="h-3.5 w-3.5" />
                  {state.email}
                </p>
              ) : (
                <EmailVerifyStep initialEmail={state.email} onVerified={onUpdated} onUsePasskey={() => {}} />
              )}
            </div>
          )}
        </div>

        {state.role === "owner" && (
          <HighRiskPasswordBox
            enabled={Boolean(state.has_password)}
            canDisable={hasOtherFactor}
            onChanged={onUpdated}
          />
        )}
      </CardContent>
    </Card>
  );
}
