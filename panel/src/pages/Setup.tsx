import { useCallback, useEffect, useRef, useState } from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AuthLayout } from "@/components/AuthLayout";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { api, humanizeError, type SetupState } from "@/lib/api";
import type { ApiError } from "@/lib/types";
import { useTier } from "@/lib/tier";
import { useBranding } from "@/lib/branding";
import { useConfig } from "@/lib/hooks";
import { SetupAuthCard } from "./setup/SetupAuthCard";
import { SetupWizard } from "./setup/SetupWizard";

function retryable(e: unknown): boolean {
  const status = (e as Partial<ApiError> | undefined)?.status;
  return status === 0 || status === 429 || (typeof status === "number" && status >= 500);
}

// Fall back to setupStatus if a one-time token was already redeemed in a prior render while the session cookie is live.
async function resolveSetupState(token: string | null): Promise<SetupState> {
  if (!token) return api.setupStatus();
  try {
    return await api.setupRedeem(token);
  } catch (redeemErr) {
    try {
      return await api.setupStatus();
    } catch {
      throw redeemErr;
    }
  }
}

export function readSetupToken(hash: string, params: URLSearchParams): string | null {
  const rawHash = hash.startsWith("#") ? hash.slice(1) : hash;
  const hashToken = rawHash ? new URLSearchParams(rawHash).get("token") : null;
  return hashToken ?? params.get("token");
}

export function Setup() {
  const [params] = useSearchParams();
  const { hash } = useLocation();
  const tokenRef = useRef<string | null>(readSetupToken(hash, params));
  const navigate = useNavigate();
  const { refresh } = useTier();
  const { t } = useTranslation("auth");
  const { name } = useBranding();
  const setupCommand = useConfig()?.nano ? "felis nano setup" : "felis setup-link -new-link";

  const [state, setState] = useState<SetupState | null>(null);
  const [booting, setBooting] = useState(true);
  const [fatal, setFatal] = useState<{ message: string; retryable: boolean } | null>(null);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let alive = true;
    const token = tokenRef.current;
    if (token && typeof window !== "undefined") {
      // Scrub the one-time setup token from the address bar while preserving Router history state.
      window.history.replaceState(window.history.state, "", "/setup");
    }
    (async () => {
      try {
        const st = await resolveSetupState(token);
        if (!alive) return;
        tokenRef.current = null;
        if (st.role !== "owner" && !st.setup_required) {
          navigate("/", { replace: true });
          return;
        }
        setState(st);
        if (!st.setup_required) {
          await refresh();
        }
      } catch (e) {
        if (alive) setFatal({ message: humanizeError(e), retryable: retryable(e) });
      } finally {
        if (alive) setBooting(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [attempt, navigate, refresh]);

  const retry = () => {
    setFatal(null);
    setBooting(true);
    setAttempt((n) => n + 1);
  };

  const reload = useCallback(async () => {
    const next = await api.setupStatus();
    setState(next);
    if (!next.setup_required) {
      await refresh();
    }
  }, [refresh]);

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
            <Button variant="outline" className="w-full" onClick={() => navigate("/login", { replace: true })}>
              {t("setup_goto_login")}
            </Button>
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
    <AuthLayout title={t("setup_title")} subtitle={t("setup_welcome", { name: state.username })}>
      <SetupAuthCard state={state} onUpdated={reload} />
    </AuthLayout>
  );
}
