import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { CheckCircle2, Loader2, Settings2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AuthLayout } from "@/components/AuthLayout";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { api, humanizeError, type SetupState } from "@/lib/api";
import type { ApiError } from "@/lib/types";
import { useTier } from "@/lib/tier";
import { useBranding } from "@/lib/branding";
import { useConfig } from "@/lib/hooks";
import { EmailStep, EmailVerifyStep, PasskeyStep } from "./setup/SetupSteps";

// Setup creates its own session, requires a passkey before SMTP exists, and retries only transient token failures.
function retryable(e: unknown): boolean {
  const status = (e as Partial<ApiError> | undefined)?.status;
  return status === 0 || status === 429 || (typeof status === "number" && status >= 500);
}

export function Setup() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const { refresh } = useTier();
  const { t } = useTranslation("auth");
  const { name } = useBranding();
  const setupCommand = useConfig()?.nano ? "felis nano setup" : "felis setup";

  const [state, setState] = useState<SetupState | null>(null);
  const [preferPasskey, setPreferPasskey] = useState(false);
  const [booting, setBooting] = useState(true);
  const [fatal, setFatal] = useState<{ message: string; retryable: boolean } | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [ready, setReady] = useState(false);
  const finishing = useRef(false);

  // Boot: redeem the URL token, or resume from the session if the token is already
  // spent (a reload). No token + no session → a dead link.
  useEffect(() => {
    let alive = true;
    (async () => {
      const token = params.get("token");
      try {
        let st: SetupState;
        if (token) {
          try {
            st = await api.setupRedeem(token);
          } catch (redeemErr) {
            // The token may already be consumed (a reload). If a session survived,
            // resume from status; otherwise surface the original redeem error.
            try {
              st = await api.setupStatus();
            } catch {
              throw redeemErr;
            }
          }
        } else {
          st = await api.setupStatus();
        }
        if (alive) setState(st);
      } catch (e) {
        if (alive) setFatal({ message: humanizeError(e), retryable: retryable(e) });
      } finally {
        if (alive) setBooting(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [params, attempt]);

  const retry = () => {
    setFatal(null);
    setBooting(true);
    setAttempt((n) => n + 1);
  };

  // reload re-reads progress after a wizard step so the view advances to the next.
  const reload = useCallback(async () => {
    setState(await api.setupStatus());
  }, []);

  // Refresh identity once so RequireAuth sees the authenticated Owner session before handing off.
  const finish = useCallback(async () => {
    if (finishing.current) return;
    finishing.current = true;
    await refresh();
    setReady(true);
  }, [refresh]);

  useEffect(() => {
    if (state && !state.setup_required) void finish();
  }, [state, finish]);

  if (booting) {
    return (
      <AuthLayout title={name}>
        <div className="flex items-center justify-center gap-2 py-8 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin" />
          {t("setup_preparing")}
        </div>
      </AuthLayout>
    );
  }

  if (fatal?.retryable) {
    return (
      <AuthLayout title={t("setup_failed_title")} subtitle={t("setup_failed_subtitle")}>
        <Card>
          <CardContent className="space-y-4 pt-6 text-sm">
            <p role="alert" className="text-muted-foreground">{fatal.message}</p>
            <Button className="w-full" onClick={retry}>
              {t("setup_retry")}
            </Button>
          </CardContent>
        </Card>
      </AuthLayout>
    );
  }

  if (fatal) {
    return (
      <AuthLayout title={t("setup_invalid_title")} subtitle={t("setup_invalid_subtitle")}>
        <Card>
          <CardContent className="space-y-4 pt-6 text-sm">
            <p role="alert" className="text-muted-foreground">{fatal.message}</p>
            <p className="text-muted-foreground">
              {t("setup_invalid_hint_prefix")}
              <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
                {setupCommand}
              </code>
              {t("setup_invalid_hint_suffix")}
            </p>
            <Button
              variant="outline"
              className="w-full"
              onClick={() => navigate("/login", { replace: true })}
            >
              {t("setup_goto_login")}
            </Button>
          </CardContent>
        </Card>
      </AuthLayout>
    );
  }

  // booting/fatal cover every other branch; state is set here.
  if (!state) return null;

  return (
    <AuthLayout title={t("setup_title")} subtitle={t("setup_welcome", { name: state.username })}>
      <Card>
        <CardContent className="space-y-4 pt-6">
          <p className="text-sm text-muted-foreground">{t("setup_game_optional")}</p>
          {!state.setup_required ? (
            ready ? (
              <div className="space-y-4 py-2">
                <div className="flex items-center gap-2 text-sm font-medium text-foreground">
                  <CheckCircle2 className="h-4 w-4 text-primary" />
                  {t("setup_done_title")}
                </div>
                <p className="text-sm text-muted-foreground">{t("setup_done_desc")}</p>
                <div className="flex flex-col gap-2">
                  <Button className="w-full" onClick={() => navigate("/admin/platform", { replace: true })}>
                    <Settings2 className="mr-2 h-4 w-4" />
                    {t("setup_goto_settings")}
                  </Button>
                  <Button variant="outline" className="w-full" onClick={() => navigate("/", { replace: true })}>
                    {t("setup_goto_dashboard")}
                  </Button>
                </div>
              </div>
            ) : (
              <div className="flex items-center justify-center gap-2 py-6 text-sm text-muted-foreground">
                <Loader2 className="h-4 w-4 animate-spin" />
                {t("setup_entering")}
              </div>
            )
          ) : state.mail_available && !state.email_verified && !preferPasskey ? (
            <EmailVerifyStep initialEmail={state.email} onVerified={reload} onUsePasskey={() => setPreferPasskey(true)} />
          ) : !state.email ? (
            <EmailStep initialEmail={state.email} onRecorded={reload} />
          ) : (
            <PasskeyStep onEnrolled={reload} onUseEmail={state.mail_available ? () => setPreferPasskey(false) : undefined} />
          )}
        </CardContent>
      </Card>
    </AuthLayout>
  );
}

