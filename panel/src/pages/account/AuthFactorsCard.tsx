import { useState, type FormEvent } from "react";
import { CheckCircle2, Copy, Loader2, ShieldAlert, Smartphone, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { TotpQrButton } from "@/components/TotpQrButton";
import { api, humanizeError } from "@/lib/api";
import { useAsync } from "@/lib/hooks";

export function AuthFactorsCard({ isOwner }: { isOwner: boolean }) {
  const { t } = useTranslation(["account", "auth"]);
  const reauth = useReauth();
  const totp = useAsync(() => api.totpStatus(), []);
  const ownerPw = useAsync(async () => (isOwner ? api.ownerPasswordStatus() : { enabled: false }), [isOwner]);

  const [pending, setPending] = useState<{ secret: string; otpauth_uri: string } | null>(null);
  const [code, setCode] = useState("");
  const [copied, setCopied] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function beginEnroll() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      const res = await reauth.guard(() => api.totpEnrollBegin());
      setPending({ secret: res.secret, otpauth_uri: res.otpauth_uri });
      setCode("");
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function finishEnroll(e: FormEvent) {
    e.preventDefault();
    if (!code.trim() || busy) return;
    setBusy(true);
    setError(null);
    try {
      await reauth.guard(() => api.totpEnrollFinish(code.trim()));
      setPending(null);
      setCode("");
      totp.reload();
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function removeTOTP() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await reauth.guard(() => api.totpDelete());
      totp.reload();
    } catch (err) {
      if (!isReauthCancelled(err)) setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function disablePassword() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await reauth.guard(() => api.ownerPasswordDisable());
      ownerPw.reload();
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

  function renderTotpBody() {
    if (totp.data?.enabled) {
      return (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border p-3.5">
          <div className="flex items-center gap-2 text-sm font-medium">
            <CheckCircle2 className="h-4 w-4 text-primary" />
            {t("account:totp_enabled_label")}
          </div>
          <Button variant="outline" size="sm" disabled={busy} onClick={() => void removeTOTP()}>
            <Trash2 className="mr-1.5 h-3.5 w-3.5" />
            {t("account:totp_remove_btn")}
          </Button>
        </div>
      );
    }
    if (!pending) {
      return (
        <Button variant="outline" size="sm" disabled={busy} onClick={() => void beginEnroll()}>
          {busy && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />}
          {t("auth:setup_totp_begin")}
        </Button>
      );
    }
    return (
      <form onSubmit={finishEnroll} className="space-y-3 rounded-lg border border-border p-4">
        <div className="space-y-1.5 rounded-md bg-muted/60 p-3">
          <p className="text-xs font-medium">{t("auth:setup_totp_secret_label")}</p>
          <div className="flex flex-wrap items-center gap-2">
            <code className="min-w-0 flex-1 break-all rounded bg-background px-2 py-1 font-mono text-xs">{pending.secret}</code>
            <TotpQrButton uri={pending.otpauth_uri} secret={pending.secret} />
            <Button type="button" variant="outline" size="sm" onClick={() => void copySecret()}>
              <Copy className="mr-1 h-3.5 w-3.5" />
              {copied ? t("auth:setup_totp_copied") : t("auth:setup_totp_copy")}
            </Button>
          </div>
        </div>
        <div className="flex flex-wrap items-end gap-2">
          <div className="flex-1 space-y-1.5">
            <Label htmlFor="account-totp-code">{t("auth:setup_totp_code_label")}</Label>
            <Input
              id="account-totp-code"
              inputMode="numeric"
              autoComplete="one-time-code"
              placeholder="123456"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              disabled={busy}
            />
          </div>
          <Button type="submit" disabled={busy || !code.trim()}>
            {busy && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />}
            {t("auth:setup_totp_verify")}
          </Button>
        </div>
      </form>
    );
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <Smartphone className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("account:totp_card_title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <p className="text-sm text-muted-foreground">{t("account:totp_card_desc")}</p>

        {renderTotpBody()}

        {isOwner && ownerPw.data?.enabled && (
          <div className="space-y-2.5 rounded-lg border border-destructive/50 bg-destructive/5 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-sm font-medium text-destructive">
                <ShieldAlert className="h-4 w-4" aria-hidden="true" />
                {t("auth:setup_password_enabled_title")}
              </div>
              <Badge variant="destructive">{t("auth:setup_password_high_risk")}</Badge>
            </div>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("auth:setup_password_enabled_desc")}</p>
            <Button variant="destructive" size="sm" disabled={busy} onClick={() => void disablePassword()}>
              {busy && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />}
              {t("auth:setup_password_disable")}
            </Button>
          </div>
        )}

        <InlineError message={error} />
        {reauth.dialog}
      </CardContent>
    </Card>
  );
}
