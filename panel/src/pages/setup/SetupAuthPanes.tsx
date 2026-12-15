import { type FormEvent, useState } from "react";
import { Copy, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { TotpQrButton } from "@/components/TotpQrButton";
import { api, humanizeError } from "@/lib/api";

export function TOTPEnrollPane({ onEnrolled }: { onEnrolled: () => Promise<void> }) {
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
    </div>
  );
}
