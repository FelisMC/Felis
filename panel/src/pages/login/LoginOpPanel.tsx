import type { FormEvent } from "react";
import { Loader2, ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError } from "@/components/MessageLine";
import { humanizeError } from "@/lib/api";
import { formatCountdown, type useOpLoginPoll } from "@/lib/opLoginPoll";

export function LoginOpPanel({
  opEmail,
  onOpEmailChange,
  opRequestId,
  opCode,
  onOpCodeChange,
  opPoll,
  submitting,
  error,
  onStart,
  onFinish,
  onBack,
  onRestart,
}: {
  opEmail: string;
  onOpEmailChange: (value: string) => void;
  opRequestId: string | null;
  opCode: string;
  onOpCodeChange: (value: string) => void;
  opPoll: ReturnType<typeof useOpLoginPoll>;
  submitting: boolean;
  error: string | null;
  onStart: (e?: FormEvent) => void;
  onFinish: (e: FormEvent) => void;
  onBack: () => void;
  onRestart: () => void;
}) {
  const { t } = useTranslation("auth");
  const opApproved = opPoll.approved;

  if (!opRequestId) {
    return (
      <form onSubmit={onStart} className="space-y-4">
        <div className="space-y-2">
          <Label htmlFor="opEmail">{t("email_address")}</Label>
          <Input
            id="opEmail"
            type="email"
            placeholder={t("email_placeholder")}
            value={opEmail}
            onChange={(e) => onOpEmailChange(e.target.value)}
            autoComplete="email"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            autoFocus
            disabled={submitting}
            aria-invalid={error ? true : undefined}
          />
          <p className="text-[11px] text-muted-foreground/80 mt-1 leading-normal">{t("op_hint")}</p>
        </div>
        <InlineError message={error} />
        <Button type="submit" className="w-full" disabled={submitting || !opEmail.trim()}>
          {submitting ? (
            <>
              <Loader2 className="mr-2 h-4 w-4 animate-spin" />
              {t("sending_otp")}
            </>
          ) : (
            <>
              <ShieldCheck className="mr-2 h-4 w-4" />
              {t("op_start_btn")}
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

  return (
    <form onSubmit={onFinish} className="space-y-4">
      <div className="rounded-md border bg-muted/40 p-3 space-y-2">
        <p className="text-[11px] text-muted-foreground leading-normal">{t("op_approve_hint")}</p>
        <p className="font-mono text-xs break-all select-all">/felis web op approve {opRequestId}</p>
      </div>

      {opPoll.expired ? (
        <p
          role="alert"
          className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200 leading-normal"
        >
          {t("op_expired")}
        </p>
      ) : (
        <div className="space-y-1">
          {opApproved ? (
            <p className="text-[11px] text-emerald-600 dark:text-emerald-400 leading-normal">{t("op_approved")}</p>
          ) : (
            <p className="inline-flex items-center gap-2 text-[11px] text-muted-foreground leading-normal">
              <Loader2 className="h-3 w-3 animate-spin" />
              {t(opPoll.retrying ? "op_poll_retrying" : "op_waiting")}
            </p>
          )}
          <p className="text-[11px] text-muted-foreground/80 leading-normal">
            {t("op_expires_in", { time: formatCountdown(opPoll.remainingMs) })}
          </p>
        </div>
      )}

      <div className="space-y-2">
        <Label htmlFor="opCode">{t("otp_code")}</Label>
        <Input
          id="opCode"
          placeholder={t("otp_placeholder")}
          value={opCode}
          onChange={(e) => onOpCodeChange(e.target.value)}
          autoComplete="one-time-code"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          disabled={submitting || opPoll.expired}
          aria-invalid={error ? true : undefined}
        />
      </div>

      <InlineError message={error ?? (opPoll.error ? humanizeError(opPoll.error) : null)} />

      {opPoll.expired ? (
        <Button type="button" className="w-full" disabled={submitting} onClick={() => void onStart()}>
          {submitting ? (
            <>
              <Loader2 className="mr-2 h-4 w-4 animate-spin" />
              {t("sending_otp")}
            </>
          ) : (
            <>
              <ShieldCheck className="mr-2 h-4 w-4" />
              {t("op_request_again")}
            </>
          )}
        </Button>
      ) : (
        <Button type="submit" className="w-full" disabled={submitting || !opCode.trim() || !opApproved}>
          {submitting ? (
            <>
              <Loader2 className="mr-2 h-4 w-4 animate-spin" />
              {t("signing_in")}
            </>
          ) : (
            <>
              <ShieldCheck className="mr-2 h-4 w-4" />
              {t("otp_btn")}
            </>
          )}
        </Button>
      )}

      <div className="mt-4 text-center">
        <button
          type="button"
          onClick={onRestart}
          className="text-xs text-muted-foreground hover:text-primary transition-colors inline-flex items-center gap-1 font-medium"
        >
          <span>←</span>
          <span>{t("op_restart")}</span>
        </button>
      </div>
    </form>
  );
}
