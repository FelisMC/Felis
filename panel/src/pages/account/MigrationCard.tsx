import { useState } from "react";
import { ArrowRightLeft, CheckCircle2, Mail, Fingerprint } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Loading, ErrorState } from "@/components/States";
import { InlineError } from "@/components/MessageLine";
import { api, humanizeError } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import { requestAssertion } from "@/lib/passkey";

export function MigrationCard({ userId, hasPasskey }: { userId?: string; hasPasskey: boolean }) {
  const { t } = useTranslation("account");
  const mig = useAsync(() => api.migrateStatus(), []);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  const [otpSent, setOtpSent] = useState(false);
  const [otpCode, setOtpCode] = useState("");

  const [targetId, setTargetId] = useState("");
  const [issued, setIssued] = useState<{ code: string; expires_at: string } | null>(null);

  const [redeemCode, setRedeemCode] = useState("");
  const [redeemed, setRedeemed] = useState<{ servers_moved: number; servers: string[] } | null>(null);

  async function run(fn: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setErr(null);
    try {
      await fn();
    } catch (e) {
      setErr(humanizeError(e));
    } finally {
      setBusy(false);
    }
  }

  // Step-up passkey confirm. The migrate begin returns go-webauthn's raw {"publicKey": ...} document, so the inner object is read here.
  function confirmWithPasskey() {
    void run(async () => {
      const options = await api.migrateConfirmPasskeyBegin();
      await api.migrateConfirmPasskeyFinish(await requestAssertion(options.publicKey));
      await mig.reload();
    });
  }

  const state = mig.data?.active ? mig.data.state : undefined;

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

        {(() => {
          if (mig.loading && !mig.data) return <Loading label={t("migration_checking")} />;
          if (mig.error) return <ErrorState error={mig.error} onRetry={mig.reload} />;
          return (
            <>
              {!mig.data?.active && !redeemed && (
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
                  {(() => {
                    if (hasPasskey) {
                      return (
                        <Button size="sm" onClick={confirmWithPasskey} disabled={busy}>
                          <Fingerprint className="mr-2 h-4 w-4" />
                          {busy ? t("migration_confirming") : t("migration_confirm_passkey_btn")}
                        </Button>
                      );
                    }
                    if (!otpSent) {
                      return (
                        <Button
                          size="sm"
                          disabled={busy}
                          onClick={() =>
                            void run(async () => {
                              await api.migrateConfirmOTPStart();
                              setOtpSent(true);
                            })
                          }
                        >
                          <Mail className="mr-2 h-4 w-4" />
                          {busy ? t("sending_code") : t("migration_confirm_otp_btn")}
                        </Button>
                      );
                    }
                    return (
                      <form
                        className="flex gap-2 max-w-md"
                        onSubmit={(e) => {
                          e.preventDefault();
                          void run(async () => {
                            await api.migrateConfirmOTPVerify(otpCode.trim());
                            // The code is spent; a later step-up (the confirmation lapsed)
                            // starts from a fresh one.
                            setOtpSent(false);
                            setOtpCode("");
                            await mig.reload();
                          });
                        }}
                      >
                        <Input
                          value={otpCode}
                          onChange={(e) => setOtpCode(e.target.value)}
                          placeholder={t("otp_code_placeholder")}
                          maxLength={6}
                          disabled={busy}
                          className="max-w-[12rem] font-mono text-center tracking-[0.2em]"
                        />
                        <Button type="submit" disabled={busy || otpCode.trim().length !== 6}>
                          {busy ? t("migration_confirming") : t("email_verify_btn")}
                        </Button>
                      </form>
                    );
                  })()}
                </div>
              )}

            {state === "confirmed" && (
              <form
                className="space-y-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  void run(async () => {
                    // Reload either way: a refusal usually means the confirmation
                    // lapsed, and the status then asks for the step-up again.
                    try {
                      setIssued(await api.migrateIssueCode(targetId.trim()));
                    } finally {
                      await mig.reload();
                    }
                  });
                }}
              >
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
                <code className="block w-fit rounded bg-muted px-3 py-2 font-mono text-base tracking-[0.2em] text-foreground select-all">
                  {issued.code}
                </code>
                <p className="text-xs text-muted-foreground">
                  {t("migration_code_desc")} ({new Date(issued.expires_at).toLocaleString()})
                </p>
              </div>
            )}

            {state === "code_issued" && !issued && (
              <p className="text-muted-foreground">
                {t("migration_code_pending")}{" "}
                {mig.data?.code_expires_at &&
                  `(${new Date(mig.data.code_expires_at).toLocaleString()})`}
              </p>
            )}

            {redeemed ? (
              <div className="flex items-center gap-2 font-medium text-foreground">
                <CheckCircle2 className="h-4 w-4 text-emerald-500" />
                {t("migration_redeemed", { count: redeemed.servers_moved })}
              </div>
            ) : (
              !mig.data?.active && (
                <form
                  className="space-y-2 border-t pt-4"
                  onSubmit={(e) => {
                    e.preventDefault();
                    void run(async () => {
                      setRedeemed(await api.migrateRedeem(redeemCode.trim()));
                    });
                  }}
                >
                  <p className="font-medium text-foreground">{t("migration_redeem_title")}</p>
                  <p className="text-muted-foreground">{t("migration_redeem_desc")}</p>
                  <div className="flex gap-2 max-w-md">
                    <Input
                      value={redeemCode}
                      onChange={(e) => setRedeemCode(e.target.value)}
                      placeholder={t("migration_redeem_placeholder")}
                      disabled={busy}
                      className="font-mono"
                    />
                    <Button type="submit" disabled={busy || !redeemCode.trim()}>
                      {busy ? t("migration_redeeming") : t("migration_redeem_btn")}
                    </Button>
                  </div>
                </form>
              )
            )}

            <InlineError message={err} />
            </>
          );
        })()}
      </CardContent>
    </Card>
  );
}

