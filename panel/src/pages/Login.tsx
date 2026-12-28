import { useState, useEffect, type SubmitEvent } from "react";
import { Navigate, useLocation, useNavigate, useSearchParams } from "react-router";
import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AuthLayout } from "@/components/AuthLayout";
import { Card, CardContent } from "@/components/ui/card";
import { useTier } from "@/lib/tier";
import { useBranding } from "@/lib/branding";
import { loginReturnPath } from "@/lib/auth";
import { api, errorCode, humanizeError, isTransient } from "@/lib/api";
import { entryAddress, loadConfig } from "@/lib/config";
import { STATUS_POLL_FAST_MS, useAsync, usePolling } from "@/lib/hooks";
import { requestAssertion } from "@/lib/passkey";
import type { ApiError, PlatformMode } from "@/lib/types";
import { opLoginDeadline, useOpLoginPoll } from "@/lib/opLoginPoll";
import { LoginHelp } from "./login/LoginHelp";
import { LoginMainPanel } from "./login/LoginMainPanel";
import { LoginOpPanel } from "./login/LoginOpPanel";
import { BindLinkedNotice, LoginBindForm, LoginPasswordForm, LoginTOTPForm } from "./login/LoginSecondaryPanels";
import { NoOwnerNotice } from "./login/NoOwnerNotice";

export function Login() {
  const { loading, identity, refresh, sessionEnded: identityEnded } = useTier();
  // An ended session keeps its identity while a page holds unsaved edits.
  const signedIn = identity !== null && !identityEnded;
  const navigate = useNavigate();
  const { t } = useTranslation("auth");
  const { name } = useBranding();
  const [searchParams] = useSearchParams();
  const returnPath = loginReturnPath(searchParams.get("next"));
  const bindLink = searchParams.get("tab") === "bind";
  // Whoever signs in without the code from the game link still has to enter it on the Account page.
  const next = bindLink ? "/account?code=1" : returnPath;
  const locationState = useLocation().state as { sessionEnded?: boolean; teamModeBlocked?: boolean } | null;
  const sessionEnded = locationState?.sessionEnded === true;
  const teamModeBlocked = locationState?.teamModeBlocked === true;

  const [activeTab, setActiveTab] = useState<"main" | "bind" | "op" | "totp" | "password">(bindLink ? "bind" : "main");
  const [totpCode, setTotpCode] = useState("");
  const [ownerPassword, setOwnerPassword] = useState("");
  const [email, setEmail] = useState("");
  const [otpCode, setOtpCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [countdown, setCountdown] = useState(0);
  const [bindCode, setBindCode] = useState("");
  const [bindLinked, setBindLinked] = useState(false);
  const [staffLinkUnproven, setStaffLinkUnproven] = useState(false);
  // Op-login request_id doubles as the handle approved in-game before finishing with email code.
  const [opEmail, setOpEmail] = useState("");
  const [opRequestId, setOpRequestId] = useState<string | null>(null);
  const [opDeadline, setOpDeadline] = useState<number | null>(null);
  const [opCode, setOpCode] = useState("");
  const [isOpHost, setIsOpHost] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [joinAddr, setJoinAddr] = useState("");
  const [ownerBound, setOwnerBound] = useState<boolean | null | undefined>(undefined);
  const [platformMode, setPlatformMode] = useState<PlatformMode>("community");
  const loginOptions = useAsync(() => api.authOptions("owner@check.local"), []);
  usePolling(loginOptions.reload, isTransient(loginOptions.error) ? STATUS_POLL_FAST_MS : null);
  const optionsPending = !loginOptions.data && !loginOptions.error;

  useEffect(() => {
    if (countdown <= 0) return;
    const timer = setTimeout(() => {
      setCountdown(countdown - 1);
    }, 1000);
    return () => clearTimeout(timer);
  }, [countdown]);

  useEffect(() => {
    void loadConfig().then((cfg) => {
      setJoinAddr(entryAddress(cfg));
      if (cfg.adminHostname && window.location.hostname === cfg.adminHostname) {
        setIsOpHost(true);
      }
    });
  }, []);

  useEffect(() => {
    let alive = true;
    api.authOwnerStatus().then(
      (res) => {
        if (!alive) return;
        setOwnerBound(res.owner_bound);
        if (res.mode) setPlatformMode(res.mode);
      },
      () => alive && setOwnerBound(null),
    );
    return () => {
      alive = false;
    };
  }, []);

  const opPoll = useOpLoginPoll(opRequestId, opDeadline);

  // Wait for identity, owner detection and the offered methods before displaying sign-in choices.
  if (loading || (!signedIn && (ownerBound === undefined || optionsPending))) {
    return (
      <AuthLayout title={name}>
        <div className="flex items-center justify-center gap-2 py-8 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin" />
          {t("common:loading")}
        </div>
      </AuthLayout>
    );
  }
  if (signedIn) {
    const redeemed = activeTab === "bind" && submitting;
    return <Navigate to={redeemed ? returnPath : next} replace />;
  }
  if (ownerBound === false) {
    // Binding the Owner enables local sign-in, which the first read of the methods found disabled.
    const onBound = () => {
      loginOptions.reload();
      setOwnerBound(true);
    };
    return <NoOwnerNotice onBound={onBound} />;
  }

  async function redeemBindCode(notStaff: boolean) {
    const code = bindCode.trim();
    if (!code || submitting) return;
    setSubmitting(true);
    setError(null);
    setStaffLinkUnproven(false);
    try {
      const { signed_in } = await api.bind(code, notStaff);
      if (!signed_in) {
        setBindLinked(true);
        setSubmitting(false);
        return;
      }
      await refresh();
      navigate(returnPath, { replace: true });
    } catch (err) {
      const reason = errorCode(err);
      setError(reason === "invalid_code" ? t("bind_code_invalid") : humanizeError(err));
      setStaffLinkUnproven(reason === "staff_link_unconfirmed");
      setSubmitting(false);
    }
  }

  function changeBindCode(value: string) {
    setBindCode(value);
    if (!staffLinkUnproven) return;
    setStaffLinkUnproven(false);
    setError(null);
  }

  async function handleSendOtp() {
    if (!email.trim() || submitting || countdown > 0) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.authEmailStart(email.trim());
      setOtpSent(true);
      setCountdown(60);
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setSubmitting(false);
    }
  }

  function changeEmail() {
    setOtpSent(false);
    setOtpCode("");
    setCountdown(0);
    setError(null);
  }

  // A code already sent belongs to the address it was sent to.
  function changeAccount(value: string) {
    setEmail(value);
    if (otpSent) changeEmail();
  }

  // Waits of an hour or more come only from the per-account sign-in limit.
  function signInError(err: unknown): string {
    const wait = (err as Partial<ApiError> | null)?.retry_after ?? 0;
    return wait >= 3600 ? `${humanizeError(err)} ${t("sign_in_locked_hint")}` : humanizeError(err);
  }

  async function handleTOTPSubmit(e: SubmitEvent) {
    e.preventDefault();
    if (!email.trim() || !totpCode.trim() || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.authTOTPLogin(email.trim(), totpCode.trim());
      await refresh();
      navigate(next, { replace: true });
    } catch (err) {
      setError(signInError(err));
      setSubmitting(false);
    }
  }

  async function handlePasswordSubmit(e: SubmitEvent) {
    e.preventDefault();
    if (!email.trim() || !ownerPassword || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.authPasswordLogin(email.trim(), ownerPassword);
      await refresh();
      navigate(next, { replace: true });
    } catch (err) {
      setError(signInError(err));
      setSubmitting(false);
    }
  }

  async function handleEmailSubmit(e: SubmitEvent) {
    e.preventDefault();
    if (!otpSent) {
      await handleSendOtp();
      return;
    }
    if (!email.trim() || !otpCode.trim() || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.authEmailVerify(email.trim(), otpCode.trim());
      await refresh();
      navigate(next, { replace: true });
    } catch (err) {
      setError(humanizeError(err));
      setSubmitting(false);
    }
  }

  async function handlePasskeyLoginClick() {
    if (submitting) return;
    setSubmitting(true);
    setError(null);

    const identifier = email.trim();
    try {
      if (identifier.includes("@")) {
        const options = await api.authPasskeyLoginBegin(identifier);
        await api.authPasskeyLoginFinish(identifier, await requestAssertion(options));
      } else {
        const options = await api.authPasskeyDiscoverableBegin();
        await api.authPasskeyDiscoverableFinish(options.login_id, await requestAssertion(options.publicKey));
      }

      await refresh();
      navigate(next, { replace: true });
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleOpStart(e?: SubmitEvent) {
    e?.preventDefault();
    if (!opEmail.trim() || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      const res = await api.opLoginStart(opEmail.trim());
      setOpCode("");
      setOpDeadline(opLoginDeadline(res.expires_at, Date.now()));
      setOpRequestId(res.request_id);
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleOpFinish(e: SubmitEvent) {
    e.preventDefault();
    if (!opRequestId || !opCode.trim() || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.opLoginFinish(opRequestId, opCode.trim());
      await refresh();
      navigate(next, { replace: true });
    } catch (err) {
      setError(humanizeError(err));
      setSubmitting(false);
    }
  }

  function switchTab(tab: "main" | "bind" | "op" | "totp" | "password") {
    setError(null);
    setOwnerPassword("");
    setBindCode("");
    setBindLinked(false);
    setStaffLinkUnproven(false);
    setActiveTab(tab);
  }

  const teamMode = platformMode === "team";
  // While the methods cannot be read, every method stays on offer.
  const offered = (method: string) => loginOptions.data?.methods.includes(method) ?? true;
  let subtitleKey = "login_subtitle";
  if (isOpHost) {
    subtitleKey = "login_subtitle_op";
  } else if (teamMode) {
    subtitleKey = "login_subtitle_team";
  }

  return (
    <AuthLayout title={name} subtitle={t(subtitleKey)}>
      {teamModeBlocked && (
        <p
          role="alert"
          className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-sm text-amber-800 dark:text-amber-200"
        >
          {t("team_mode_blocked_notice")}
        </p>
      )}
      {sessionEnded && !teamModeBlocked && (
        <p
          role="status"
          className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-sm text-amber-800 dark:text-amber-200"
        >
          {t("session_ended_notice")}
        </p>
      )}
      <Card>
        <CardContent className="p-6 sm:p-7">
          {activeTab === "main" && (
            <LoginMainPanel
              isOpHost={isOpHost}
              passwordEnabled={offered("password")}
              emailEnabled={offered("email_otp")}
              passkeyEnabled={offered("passkey")}
              totpEnabled={offered("totp")}
              email={email}
              onEmailChange={setEmail}
              otpCode={otpCode}
              onOtpCodeChange={setOtpCode}
              otpSent={otpSent}
              countdown={countdown}
              submitting={submitting}
              error={error}
              onSendOtp={() => void handleSendOtp()}
              onChangeEmail={changeEmail}
              onEmailSubmit={(e) => void handleEmailSubmit(e)}
              onPasskeyLogin={() => void handlePasskeyLoginClick()}
              onSwitchTab={switchTab}
            />
          )}

          {activeTab === "totp" && (
            <LoginTOTPForm
              email={email}
              onEmailChange={changeAccount}
              totpCode={totpCode}
              onTotpCodeChange={setTotpCode}
              submitting={submitting}
              error={error}
              onSubmit={(e) => void handleTOTPSubmit(e)}
              onBack={() => switchTab("main")}
            />
          )}

          {activeTab === "password" && (
            <LoginPasswordForm
              email={email}
              onEmailChange={changeAccount}
              ownerPassword={ownerPassword}
              onOwnerPasswordChange={setOwnerPassword}
              submitting={submitting}
              error={error}
              onSubmit={(e) => void handlePasswordSubmit(e)}
              onBack={() => switchTab("main")}
            />
          )}

          {activeTab === "bind" && bindLinked && <BindLinkedNotice onBack={() => switchTab("main")} />}
          {activeTab === "bind" && !bindLinked && (
            <LoginBindForm
              bindCode={bindCode}
              onBindCodeChange={changeBindCode}
              joinAddr={joinAddr}
              teamMode={teamMode}
              submitting={submitting}
              error={error}
              onNotStaff={staffLinkUnproven ? () => void redeemBindCode(true) : undefined}
              onSubmit={(e) => {
                e.preventDefault();
                void redeemBindCode(false);
              }}
              onBack={() => switchTab("main")}
            />
          )}

          {activeTab === "op" && (
            <LoginOpPanel
              opEmail={opEmail}
              onOpEmailChange={setOpEmail}
              opRequestId={opRequestId}
              opCode={opCode}
              onOpCodeChange={setOpCode}
              opPoll={opPoll}
              submitting={submitting}
              error={error}
              onStart={(e) => void handleOpStart(e)}
              onFinish={(e) => void handleOpFinish(e)}
              onBack={() => switchTab("main")}
              onRestart={() => {
                setOpRequestId(null);
                setOpDeadline(null);
                setOpCode("");
                switchTab("op");
              }}
            />
          )}
        </CardContent>
      </Card>
      <LoginHelp />
    </AuthLayout>
  );
}
