import { useCallback, useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AuthLayout } from "@/components/AuthLayout";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { api, errorCode, humanizeError, isTransient, type SetupState } from "@/lib/api";
import { useTier } from "@/lib/tier";
import { useBranding } from "@/lib/branding";
import { useConfig } from "@/lib/hooks";
import { SetupAuthCard } from "./setup/SetupAuthCard";
import { SetupWizard } from "./setup/SetupWizard";

let redeemed: { token: string; answer: Promise<SetupState> } | null = null;

// The server accepts a token once, so a remount within this page load reads the status after the first redemption.
async function resolveSetupState(token: string | null): Promise<SetupState> {
  if (!token) return api.setupStatus();
  if (redeemed?.token === token) {
    await redeemed.answer;
    return api.setupStatus();
  }
  redeemed = { token, answer: api.setupRedeem(token) };
  try {
    return await redeemed.answer;
  } catch (e) {
    redeemed = null;
    throw e;
  }
}

function hasSignInMethod(st: SetupState): boolean {
  return st.has_passkey || Boolean(st.has_totp) || (st.email_verified && st.mail_available);
}

interface SetupFailure {
  message: string;
  retryable: boolean;
  /** The account this browser is signed in with while the link was refused. */
  signedIn: SetupState | null;
  /** The link stays valid and opens at the server's IP address. */
  linkUnused: boolean;
}

export function Setup() {
  const { hash } = useLocation();
  const tokenRef = useRef<string | null>(new URLSearchParams(hash.slice(1)).get("token"));
  const navigate = useNavigate();
  const { refresh } = useTier();
  const { t } = useTranslation("auth");
  const { name } = useBranding();
  const nano = useConfig()?.nano;

  const [state, setState] = useState<SetupState | null>(null);
  const [booting, setBooting] = useState(true);
  const [fatal, setFatal] = useState<SetupFailure | null>(null);
  const [attempt, setAttempt] = useState(0);

  // Only the Owner has a wizard to finish; everyone else enters the panel once a sign-in method exists.
  const enter = useCallback(
    async (st: SetupState) => {
      if (st.role !== "owner" && !st.setup_required) {
        await refresh();
        navigate(hasSignInMethod(st) ? "/" : "/account", { replace: true });
        return;
      }
      setState(st);
      if (!st.setup_required) await refresh();
    },
    [navigate, refresh],
  );

  useEffect(() => {
    let alive = true;
    const token = tokenRef.current;
    if (token) {
      // Scrub the one-time setup token from the address bar while preserving Router history state.
      window.history.replaceState(window.history.state, "", "/setup");
    }
    (async () => {
      try {
        const st = await resolveSetupState(token);
        if (!alive) return;
        tokenRef.current = null;
        await enter(st);
      } catch (e) {
        const retryable = isTransient(e);
        const signedIn = token && !retryable ? await api.setupStatus().catch(() => null) : null;
        const linkUnused = errorCode(e) === "setup_needs_ip_address";
        if (alive) setFatal({ message: humanizeError(e), retryable, signedIn, linkUnused });
      } finally {
        if (alive) setBooting(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [attempt, enter]);

  const retry = () => {
    setFatal(null);
    setBooting(true);
    setAttempt((n) => n + 1);
  };

  const continueAs = async (st: SetupState) => {
    setBooting(true);
    setFatal(null);
    await enter(st);
    setBooting(false);
  };

  const reload = useCallback(async () => enter(await api.setupStatus()), [enter]);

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
    const { signedIn, linkUnused } = fatal;
    const hostSteps = nano
      ? [{ hint: t("setup_invalid_no_method"), command: "felis nano setup" }]
      : [
          { hint: t("setup_invalid_no_method"), command: "sudo felis setup-link" },
          { hint: t("setup_invalid_locked_out"), command: "sudo felis break-glass" },
        ];
    return (
      <AuthLayout title={t("setup_invalid_title")} subtitle={linkUnused ? undefined : t("setup_invalid_subtitle")}>
        <Card>
          <CardContent className="space-y-4 pt-6 text-sm">
            <p role="alert" className="text-muted-foreground">{fatal.message}</p>
            {!linkUnused && (
              <>
                <p className="text-muted-foreground">{t("setup_invalid_ask_owner")}</p>
                {hostSteps.map(({ hint, command }) => (
                  <div key={command} className="space-y-1.5 text-muted-foreground">
                    <p>{hint}</p>
                    <code className="inline-block select-all rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
                      {command}
                    </code>
                  </div>
                ))}
              </>
            )}
            {signedIn ? (
              <>
                <p className="text-muted-foreground">{t("setup_invalid_signed_in", { name: signedIn.username })}</p>
                <Button variant="outline" className="w-full" onClick={() => void continueAs(signedIn)}>
                  {t("setup_continue_as", { name: signedIn.username })}
                </Button>
              </>
            ) : (
              <Button variant="outline" className="w-full" onClick={() => navigate("/login", { replace: true })}>
                {t("setup_goto_login")}
              </Button>
            )}
          </CardContent>
        </Card>
      </AuthLayout>
    );
  }

  if (!state) return null;

  if (state.role === "owner") {
    return <SetupWizard state={state} onStateUpdated={reload} />;
  }

  return (
    <AuthLayout title={t("setup_account_title")} subtitle={t("setup_account_welcome", { name: state.username })}>
      <SetupAuthCard state={state} onUpdated={reload} />
    </AuthLayout>
  );
}
