import { type FormEvent, useState } from "react";
import { Copy, Loader2, ShieldAlert } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { TotpQrButton } from "@/components/TotpQrButton";
import { api, humanizeError } from "@/lib/api";

export function TOTPEnrollPane({ onEnrolled }: { onEnrolled: () => Promise<void> }) {
  const { t } = useTranslation("auth");
  const reauth = useReauth();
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
      const data = await reauth.guard(() => api.totpEnrollBegin());
      setPending({ secret: data.secret, otpauth_uri: data.otpauth_uri });
      setCode("");
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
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
      await reauth.guard(() => api.totpEnrollFinish(code.trim()));
      setPending(null);
      setCode("");
      await onEnrolled();
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function copySecret() {
    if (!pending || !navigator.clipboard?.writeText) return;
    try {
      await navigator.clipboard.writeText(pending.secret);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      // Clipboard write requires secure context and permission.
    }
  }

  return (
    <div className="space-y-4">
      <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_totp_desc")}</p>
      {!pending ? (
        <div className="space-y-2">
          <InlineError message={error} />
          <Button type="button" variant="outline" disabled={busy} onClick={() => void begin()}>
            {busy && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("setup_totp_begin")}
          </Button>
        </div>
      ) : (
        <form onSubmit={finish} className="space-y-4">
          <div className="space-y-2 rounded-md bg-muted/50 p-3.5">
            <p className="text-xs font-medium text-foreground">{t("setup_totp_secret_label")}</p>
            <div className="flex flex-wrap items-center gap-2">
              <code className="min-w-0 flex-1 break-all rounded bg-background px-2.5 py-1.5 font-mono text-xs">
                {pending.secret}
              </code>
              <TotpQrButton uri={pending.otpauth_uri} secret={pending.secret} />
              <Button type="button" variant="outline" size="sm" onClick={() => void copySecret()}>
                <Copy className="mr-1 h-3.5 w-3.5" />
                {copied ? t("setup_totp_copied") : t("setup_totp_copy")}
              </Button>
            </div>
          </div>
          <div className="flex flex-wrap items-end gap-3">
            <div className="min-w-48 flex-1 space-y-1.5">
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
            <Button type="submit" disabled={busy || !code.trim()}>
              {busy && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
              {t("setup_totp_verify")}
            </Button>
          </div>
          <InlineError message={error} />
        </form>
      )}
      {reauth.dialog}
    </div>
  );
}

export function EmergencyPasswordPane({
  enabled,
  canDisable,
  onChanged,
}: {
  enabled: boolean;
  canDisable: boolean;
  onChanged: () => Promise<void>;
}) {
  const { t } = useTranslation("auth");
  const reauth = useReauth();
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
      await reauth.guard(() => api.ownerPasswordSet(password, true));
      setPassword("");
      setConfirm("");
      setAck(false);
      await onChanged();
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function disable() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await reauth.guard(() => api.ownerPasswordDisable());
      await onChanged();
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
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
        {reauth.dialog}
      </div>
    );
  }

  return (
    <form onSubmit={enable} className="space-y-3.5">
      <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_password_collapsed_desc")}</p>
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
      <Button type="submit" variant="destructive" size="sm" disabled={busy || !ack || password.length < 12 || password !== confirm}>
        {busy && <Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />}
        {t("setup_password_submit")}
      </Button>
      {reauth.dialog}
    </form>
  );
}
