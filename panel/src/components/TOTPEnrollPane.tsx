import { type SubmitEvent, useEffect, useState } from "react";
import { Copy, Smartphone } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { TotpQrButton } from "@/components/TotpQrButton";
import { api, errorCode } from "@/lib/api";
import { useAsyncAction, useClipboard } from "@/lib/hooks";

/** TOTPEnrollPane binds an authenticator app: it issues a secret, then checks the first code. */
export function TOTPEnrollPane({
  onEnrolled,
  onRecheck,
  onDraftChange,
  beginLabel,
}: {
  onEnrolled: () => void | Promise<void>;
  /** Reads the stored state again after an answer that leaves open whether the authenticator is active. */
  onRecheck?: () => void | Promise<void>;
  onDraftChange?: (draft: boolean) => void;
  beginLabel?: string;
}) {
  const { t } = useTranslation("auth");
  const { run, busy, message } = useAsyncAction();
  const clipboard = useClipboard();
  const [pending, setPending] = useState<{ secret: string; otpauth_uri: string } | null>(null);
  const [code, setCode] = useState("");
  const draft = pending !== null;

  useEffect(() => {
    onDraftChange?.(draft);
  }, [onDraftChange, draft]);

  function begin() {
    return run(async () => {
      setPending(await api.totpEnrollBegin());
      setCode("");
    });
  }

  async function afterFailure(reason: string | undefined) {
    const secretGone = reason === "totp_not_pending" || reason === "totp_enroll_expired";
    if (secretGone) setPending(null);
    if (!secretGone && reason !== "request_outcome_unknown") return;
    await Promise.resolve(onRecheck?.()).catch(() => undefined);
  }

  function finish(e: SubmitEvent) {
    e.preventDefault();
    if (!code.trim() || busy) return;
    void run(async () => {
      try {
        await api.totpEnrollFinish(code.trim());
      } catch (err) {
        const reason = errorCode(err);
        await afterFailure(reason);
        throw reason === "invalid_totp_code" ? new Error(t("setup_totp_code_mismatch")) : err;
      }
      setPending(null);
      await onEnrolled();
    });
  }

  if (!pending) {
    return (
      <div className="space-y-2">
        <InlineError message={message?.text} />
        <Button type="button" variant={beginLabel ? "outline" : "default"} loading={busy} onClick={() => void begin()}>
          {beginLabel ?? t("setup_totp_begin")}
        </Button>
      </div>
    );
  }

  return (
    <form onSubmit={finish} className="space-y-4">
      <div className="space-y-2 rounded-md bg-muted/50 p-3.5">
        <p className="text-xs font-medium text-foreground">{t("setup_totp_secret_label")}</p>
        <div className="flex flex-wrap items-center gap-2">
          <code className="min-w-0 flex-1 break-all rounded bg-background px-2.5 py-1.5 font-mono text-xs pointer-coarse:basis-full">
            {pending.secret}
          </code>
          <Button asChild variant="outline" size="sm" className="hidden pointer-coarse:inline-flex">
            <a href={pending.otpauth_uri}>
              <Smartphone />
              {t("setup_totp_open_app")}
            </a>
          </Button>
          <TotpQrButton uri={pending.otpauth_uri} secret={pending.secret} />
          <Button type="button" variant="outline" size="sm" onClick={() => void clipboard.copy(pending.secret)}>
            <Copy />
            {clipboard.state === "copied" ? t("setup_totp_copied") : t("setup_totp_copy")}
          </Button>
        </div>
        <InlineError message={clipboard.state === "failed" ? t("common:copy_failed") : null} className="text-xs" />
      </div>
      <div className="flex flex-wrap items-end gap-3">
        <div className="min-w-48 flex-1 space-y-1.5">
          <Label htmlFor="totp-enroll-code">{t("setup_totp_code_label")}</Label>
          <Input
            id="totp-enroll-code"
            inputMode="numeric"
            autoComplete="one-time-code"
            placeholder="123456"
            value={code}
            onChange={(e) => setCode(e.target.value)}
            disabled={busy}
          />
        </div>
        <Button type="submit" loading={busy} disabled={!code.trim()}>
          {t("setup_totp_verify")}
        </Button>
        <Button type="button" variant="outline" disabled={busy} onClick={() => void begin()}>
          {t("setup_totp_regenerate")}
        </Button>
      </div>
      <InlineError message={message?.text} />
    </form>
  );
}
