import { useId, useState, type SubmitEvent } from "react";
import { ArrowRightLeft, Mail, Fingerprint } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { DisclosureSummary } from "@/components/ui/disclosure-summary";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { CopyButton } from "@/components/CopyButton";
import { ErrorState, Loading, RefreshError } from "@/components/States";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { ResendCodeButton } from "@/components/ResendCodeButton";
import { api } from "@/lib/api";
import { useAsync, useAsyncAction, usePolling, useResendCooldown } from "@/lib/hooks";
import { requestAssertion } from "@/lib/passkey";

interface ConfirmMethods {
  hasPasskey: boolean;
  hasTOTP: boolean;
  /** A verified address on a host that sends mail. */
  mailWorks: boolean;
}

export function MigrationCard({ userId, ...methods }: ConfirmMethods & { userId?: string }) {
  const { t } = useTranslation("account");
  const mig = useAsync(() => api.migrateStatus(), []);
  const { run, busy, message, clear } = useAsyncAction();
  const [targetId, setTargetId] = useState("");
  const [issued, setIssued] = useState<{ code: string; expires_at: string } | null>(null);
  const [serversMoved, setServersMoved] = useState<number | null>(null);

  const active = mig.data?.active === true;
  const state = active ? mig.data?.state : undefined;
  usePolling(mig.reload, 15_000);

  function confirmed() {
    clear();
    mig.reload();
  }

  function issue(e: SubmitEvent) {
    e.preventDefault();
    void run(async () => {
      // Reload either way, because a refusal usually means the confirmation lapsed and the step-up is due again.
      try {
        setIssued(await api.migrateIssueCode(targetId.trim()));
      } finally {
        mig.reload();
      }
    });
  }

  function renderSteps() {
    if (mig.loading && !mig.data) return <Loading label={t("migration_checking")} />;
    if (mig.error && !mig.data) return <ErrorState error={mig.error} onRetry={mig.reload} />;
    return (
      <>
        {!!mig.error && <RefreshError error={mig.error} />}
        {!active && serversMoved === null && (
          <p className="text-muted-foreground">
            {t("migration_none_prefix")}
            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
              /felis migrate
            </code>
            {t("migration_none_suffix")}
          </p>
        )}

        {state === "initiated" && (
          <div className="space-y-2">
            <p className="font-medium text-foreground">{t("migration_confirm_title")}</p>
            <p className="text-muted-foreground">{t("migration_confirm_desc")}</p>
            <ConfirmStep {...methods} onConfirmed={confirmed} />
          </div>
        )}

        {state === "confirmed" && (
          <form className="space-y-2" onSubmit={issue}>
            <p className="font-medium text-foreground">{t("migration_issue_title")}</p>
            <p className="text-muted-foreground">{t("migration_issue_desc")}</p>
            {mig.data?.confirm_expires_at && (
              <p className="text-xs text-muted-foreground">
                {t("migration_issue_deadline", {
                  time: new Date(mig.data.confirm_expires_at).toLocaleTimeString(),
                })}
              </p>
            )}
            <div className="flex gap-2 max-w-md">
              <Input
                value={targetId}
                onChange={(e) => setTargetId(e.target.value)}
                placeholder={t("migration_target_placeholder")}
                disabled={busy}
                className="font-mono"
              />
              <Button type="submit" disabled={busy || !targetId.trim()}>
                {busy ? t("migration_issuing") : t("migration_issue_btn")}
              </Button>
            </div>
          </form>
        )}

        {issued && state === "code_issued" && (
          <div className="space-y-2">
            <p className="font-medium text-foreground">{t("migration_code_title")}</p>
            <div className="flex items-center gap-2">
              <code className="rounded bg-muted px-3 py-2 font-mono text-base tracking-[0.2em] text-foreground select-all">
                {issued.code}
              </code>
              <CopyButton text={issued.code} label={t("common:copy")} />
            </div>
            <p className="text-xs text-muted-foreground">
              {t("migration_code_desc")} ({new Date(issued.expires_at).toLocaleString()})
            </p>
          </div>
        )}

        {state === "code_issued" && !issued && (
          <div className="space-y-1 text-muted-foreground">
            <p>
              {t("migration_code_pending")}{" "}
              {mig.data?.code_expires_at && `(${new Date(mig.data.code_expires_at).toLocaleString()})`}
            </p>
            <p>{t("migration_code_lost")}</p>
          </div>
        )}

        <InlineError message={message?.text} />

        {serversMoved === null ? (
          <RedeemSection folded={active} onRedeemed={setServersMoved} />
        ) : (
          <MessageLine kind="success" message={t("migration_redeemed", { count: serversMoved })} />
        )}
      </>
    );
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ArrowRightLeft className="h-4 w-4 text-primary" /> {t("migration")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4 text-sm">
        <p className="text-muted-foreground">{t("migration_desc")}</p>
        {userId && (
          <div className="flex items-center gap-2 text-muted-foreground">
            <span className="text-xs uppercase tracking-wide">{t("account_id")}</span>
            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground select-all">
              {userId}
            </code>
          </div>
        )}
        {renderSteps()}
      </CardContent>
    </Card>
  );
}

function ConfirmStep({ hasPasskey, hasTOTP, mailWorks, onConfirmed }: ConfirmMethods & { onConfirmed: () => void }) {
  const { t } = useTranslation("account");
  if (hasPasskey) return <PasskeyConfirm onConfirmed={onConfirmed} />;
  if (!hasTOTP && !mailWorks) return <p className="text-muted-foreground">{t("migration_confirm_no_factor")}</p>;
  return (
    <div className="space-y-4">
      {hasTOTP && (
        <CodeForm label={t("migration_confirm_totp_label")} verify={api.migrateConfirmTOTP} onConfirmed={onConfirmed} />
      )}
      {mailWorks && <MailConfirm onConfirmed={onConfirmed} />}
    </div>
  );
}

function PasskeyConfirm({ onConfirmed }: { onConfirmed: () => void }) {
  const { t } = useTranslation("account");
  const { run, busy, message } = useAsyncAction();

  // The migrate begin returns go-webauthn's raw {"publicKey": ...} document, so the inner object is read here.
  async function confirm() {
    const options = await api.migrateConfirmPasskeyBegin();
    await api.migrateConfirmPasskeyFinish(await requestAssertion(options.publicKey));
    onConfirmed();
  }

  return (
    <div className="space-y-2">
      <Button size="sm" onClick={() => void run(confirm)} disabled={busy}>
        <Fingerprint />
        {busy ? t("migration_confirming") : t("migration_confirm_passkey_btn")}
      </Button>
      <InlineError message={message?.text} />
    </div>
  );
}

function MailConfirm({ onConfirmed }: { onConfirmed: () => void }) {
  const { t } = useTranslation("account");
  const { run, busy, message } = useAsyncAction();
  const [sent, setSent] = useState(0);
  const resend = useResendCooldown();

  async function send() {
    await api.migrateConfirmOTPStart();
    setSent((count) => count + 1);
    resend.start();
  }

  return (
    <div className="space-y-2">
      {sent > 0 ? (
        <>
          <CodeForm key={sent} label={t("email_otp_sent")} verify={api.migrateConfirmOTPVerify} onConfirmed={onConfirmed} />
          <ResendCodeButton size="sm" variant="outline" seconds={resend.seconds} disabled={busy} onClick={() => void run(send)} />
        </>
      ) : (
        <Button size="sm" variant="outline" onClick={() => void run(send)} disabled={busy}>
          <Mail />
          {busy ? t("sending_code") : t("migration_confirm_otp_btn")}
        </Button>
      )}
      <InlineError message={message?.text} />
    </div>
  );
}

interface CodeFormProps {
  label: string;
  verify: (code: string) => Promise<unknown>;
  onConfirmed: () => void;
}

function CodeForm({ label, verify, onConfirmed }: CodeFormProps) {
  const { t } = useTranslation("account");
  const { run, busy, message } = useAsyncAction();
  const id = useId();
  const [code, setCode] = useState("");

  function submit(e: SubmitEvent) {
    e.preventDefault();
    void run(async () => {
      await verify(code.trim());
      onConfirmed();
    });
  }

  return (
    <form className="space-y-2" onSubmit={submit}>
      <Label htmlFor={id}>{label}</Label>
      <div className="flex gap-2 max-w-md">
        <Input
          id={id}
          inputMode="numeric"
          autoComplete="one-time-code"
          value={code}
          onChange={(e) => setCode(e.target.value)}
          placeholder={t("otp_code_placeholder")}
          maxLength={6}
          disabled={busy}
          className="max-w-48 font-mono text-center tracking-[0.2em]"
        />
        <Button type="submit" disabled={busy || code.trim().length !== 6}>
          {busy ? t("migration_confirming") : t("email_verify_btn")}
        </Button>
      </div>
      <InlineError message={message?.text} />
    </form>
  );
}

function RedeemSection({ folded, onRedeemed }: { folded: boolean; onRedeemed: (serversMoved: number) => void }) {
  const { t } = useTranslation("account");
  if (folded) {
    return (
      <details className="group border-t pt-4 open:space-y-2">
        <DisclosureSummary>{t("migration_redeem_title")}</DisclosureSummary>
        <RedeemForm onRedeemed={onRedeemed} />
      </details>
    );
  }
  return (
    <div className="space-y-2 border-t pt-4">
      <p className="font-medium text-foreground">{t("migration_redeem_title")}</p>
      <RedeemForm onRedeemed={onRedeemed} />
    </div>
  );
}

function RedeemForm({ onRedeemed }: { onRedeemed: (serversMoved: number) => void }) {
  const { t } = useTranslation("account");
  const { run, busy, message } = useAsyncAction();
  const [code, setCode] = useState("");

  function redeem(e: SubmitEvent) {
    e.preventDefault();
    void run(async () => onRedeemed((await api.migrateRedeem(code.trim())).servers_moved));
  }

  return (
    <form className="space-y-2" onSubmit={redeem}>
      <p className="text-muted-foreground">{t("migration_redeem_desc")}</p>
      <div className="flex gap-2 max-w-md">
        <Input
          value={code}
          onChange={(e) => setCode(e.target.value)}
          placeholder={t("migration_redeem_placeholder")}
          disabled={busy}
          className="font-mono"
        />
        <Button type="submit" disabled={busy || !code.trim()}>
          {busy ? t("migration_redeeming") : t("migration_redeem_btn")}
        </Button>
      </div>
      <InlineError message={message?.text} />
    </form>
  );
}
