import { useState, useEffect, type FormEvent } from "react";
import { Navigate, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { Loader2, KeyRound, Mail, Fingerprint, ShieldCheck, RefreshCw, Smartphone } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AuthLayout } from "@/components/AuthLayout";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useTier } from "@/lib/tier";
import { useBranding } from "@/lib/branding";
import { loginReturnPath } from "@/lib/auth";
import { api, humanizeError } from "@/lib/api";
import { entryAddress, loadConfig } from "@/lib/config";
import { CopyAddress } from "@/components/CopyAddress";
import { requestAssertion } from "@/lib/passkey";
import { InlineError } from "@/components/MessageLine";
import type { PlatformMode } from "@/lib/types";
import { formatCountdown, opLoginDeadline, useOpLoginPoll } from "@/lib/opLoginPoll";
import { cn } from "@/lib/utils";

export function Login() {
  const { loading, identity, refresh } = useTier();
  const navigate = useNavigate();
  const { t } = useTranslation("auth");
  const { name } = useBranding();
  const [searchParams] = useSearchParams();
  const next = loginReturnPath(searchParams.get("next"));
  const locationState = useLocation().state as { sessionEnded?: boolean; teamModeBlocked?: boolean } | null;
  const sessionEnded = locationState?.sessionEnded === true;
  const teamModeBlocked = locationState?.teamModeBlocked === true;

  const [activeTab, setActiveTab] = useState<"main" | "bind" | "op" | "totp" | "password">("main");
  const [totpCode, setTotpCode] = useState("");
  const [ownerPassword, setOwnerPassword] = useState("");
  const [passwordEnabled, setPasswordEnabled] = useState(false);
  const [email, setEmail] = useState("");
  const [otpCode, setOtpCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [countdown, setCountdown] = useState(0);
  const [bindCode, setBindCode] = useState("");
  // Op-login (staff door): start → wait for the in-game vouch → finish with the
  // mailed code. request_id doubles as the handle an online admin approves.
  const [opEmail, setOpEmail] = useState("");
  const [opRequestId, setOpRequestId] = useState<string | null>(null);
  const [opDeadline, setOpDeadline] = useState<number | null>(null);
  const [opCode, setOpCode] = useState("");
  const [isOpHost, setIsOpHost] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Where Minecraft players join for a code; empty until config.json is read, or
  // when it cannot be.
  const [joinAddr, setJoinAddr] = useState("");
  const [ownerBound, setOwnerBound] = useState<boolean | null | undefined>(undefined);
  const [platformMode, setPlatformMode] = useState<PlatformMode>("community");

  // Countdown timer for OTP resend
  useEffect(() => {
    if (countdown <= 0) return;
    const timer = setTimeout(() => {
      setCountdown(countdown - 1);
    }, 1000);
    return () => clearTimeout(timer);
  }, [countdown]);

  // The operator hostname changes the copy, while every visit starts with the
  // login methods (including passkeys). Staff explicitly choose vouched login.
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
    api.authOptions("owner@check.local").then(
      (res) => { if (alive) setPasswordEnabled(res.methods.includes("password")); },
      () => {},
    );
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

  // Polls until the in-game approval lands, the request's deadline passes, or the
  // server refuses outright.
  const opPoll = useOpLoginPoll(opRequestId, opDeadline);
  const opApproved = opPoll.approved;

  // Wait for identity and owner detection before displaying sign-in choices.
  if (loading || (!identity && ownerBound === undefined)) {
    return (
      <AuthLayout title={name}>
        <div className="flex items-center justify-center gap-2 py-8 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin" />
          {t("common:loading")}
        </div>
      </AuthLayout>
    );
  }
  if (identity) return <Navigate to={next} replace />;
  if (ownerBound === false) {
    return <NoOwnerNotice onBound={() => setOwnerBound(true)} />;
  }

  async function handleBindSubmit(e: FormEvent) {
    e.preventDefault();
    const code = bindCode.trim();
    if (!code || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.bind(code);
      await refresh();
      navigate(next, { replace: true });
    } catch (err) {
      setError(humanizeError(err));
      setSubmitting(false);
    }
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

  async function handleTOTPSubmit(e: FormEvent) {
    e.preventDefault();
    if (!email.trim() || !totpCode.trim() || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.authTOTPLogin(email.trim(), totpCode.trim());
      await refresh();
      navigate(next, { replace: true });
    } catch (err) {
      setError(humanizeError(err));
      setSubmitting(false);
    }
  }

  async function handlePasswordSubmit(e: FormEvent) {
    e.preventDefault();
    if (!email.trim() || !ownerPassword || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.authPasswordLogin(email.trim(), ownerPassword);
      await refresh();
      navigate(next, { replace: true });
    } catch (err) {
      setError(humanizeError(err));
      setSubmitting(false);
    }
  }

  async function handleEmailSubmit(e: FormEvent) {
    e.preventDefault();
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
      if (!identifier) {
        // Discoverable (Usernameless) passkey login
        const options = await api.authPasskeyDiscoverableBegin();
        await api.authPasskeyDiscoverableFinish(options.login_id, await requestAssertion(options.publicKey));
      } else {
        // Email-first passkey login
        if (!identifier.includes("@")) {
          throw new Error(t("passkey_email_hint"));
        }

        const options = await api.authPasskeyLoginBegin(identifier);
        await api.authPasskeyLoginFinish(identifier, await requestAssertion(options));
      }

      await refresh();
      navigate(next, { replace: true });
    } catch (err: any) {
      setError(humanizeError(err));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleOpStart(e?: FormEvent) {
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

  async function handleOpFinish(e: FormEvent) {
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
    setActiveTab(tab);
  }

  const teamMode = platformMode === "team";
  let subtitleKey = "login_subtitle";
  if (isOpHost) {
    subtitleKey = "login_subtitle_op";
  } else if (teamMode) {
    subtitleKey = "login_subtitle_team";
  }

  function otpButtonContent() {
    if (submitting && !otpSent) {
      return (
        <>
          <Loader2 className="mr-1 h-3 w-3 animate-spin" />
          {t("sending_otp")}
        </>
      );
    }
    if (countdown > 0) return `${countdown}${t("resend_in")}`;
    return t("send_otp");
  }

  return (
    <AuthLayout
      title={name}
      subtitle={t(subtitleKey)}
    >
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
            <div className="space-y-4">
              {isOpHost && (
                <div className="space-y-3">
                  <Button
                    type="button"
                    className="w-full justify-center gap-2 font-medium"
                    onClick={handlePasskeyLoginClick}
                    disabled={submitting}
                  >
                    <Fingerprint className="h-4 w-4" />
                    {t("passkey_btn")}
                  </Button>
                  <p className="text-xs leading-relaxed text-muted-foreground">{t("op_methods_hint")}</p>
                  <div className="relative my-2">
                    <div className="absolute inset-0 flex items-center">
                      <div className="w-full border-t border-muted" />
                    </div>
                    <div className="relative flex justify-center text-[10px] uppercase">
                      <span className="bg-card px-2 text-muted-foreground font-semibold tracking-wider">
                        {t("or_divider")}
                      </span>
                    </div>
                  </div>
                </div>
              )}
              <form onSubmit={handleEmailSubmit} className="space-y-4">
                <div className="space-y-2">
                  <Label htmlFor="email">{t("email_address")}</Label>
                  <div className="flex gap-2">
                    <Input
                      id="email"
                      type="email"
                      placeholder={t("email_placeholder")}
                      value={email}
                      onChange={(e) => setEmail(e.target.value)}
                      autoComplete="email webauthn"
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      autoFocus
                      disabled={submitting || otpSent}
                      aria-invalid={error ? true : undefined}
                      className="flex-1"
                    />
                    <Button
                      type="button"
                      variant="outline"
                      onClick={handleSendOtp}
                      disabled={submitting || !email.trim() || countdown > 0}
                      className="shrink-0 font-normal"
                    >
                      {otpButtonContent()}
                    </Button>
                  </div>
                  {otpSent && (
                    <p className="text-[11px] text-emerald-600 dark:text-emerald-400 mt-1 leading-normal">
                      {t("otp_sent")}
                    </p>
                  )}
                </div>

                {otpSent && (
                  <div className="space-y-2">
                    <Label htmlFor="otpCode">{t("otp_code")}</Label>
                    <Input
                      id="otpCode"
                      placeholder={t("otp_placeholder")}
                      value={otpCode}
                      onChange={(e) => setOtpCode(e.target.value)}
                      autoComplete="one-time-code"
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      autoFocus
                      disabled={submitting}
                      aria-invalid={error ? true : undefined}
                    />
                  </div>
                )}

                <InlineError message={error} />

                {otpSent && (
                  <Button
                    type="submit"
                    className="w-full"
                    disabled={submitting || !otpCode.trim()}
                  >
                    {submitting ? (
                      <>
                        <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                        {t("signing_in")}
                      </>
                    ) : (
                      <>
                        <Mail className="mr-2 h-4 w-4" />
                        {t("otp_btn")}
                      </>
                    )}
                  </Button>
                )}
              </form>

              <div className="relative my-2">
                <div className="absolute inset-0 flex items-center">
                  <div className="w-full border-t border-muted" />
                </div>
                <div className="relative flex justify-center text-[10px] uppercase">
                  <span className="bg-card px-2 text-muted-foreground font-semibold tracking-wider">
                    {t("or_divider")}
                  </span>
                </div>
              </div>

              <div className="space-y-2">
                {!isOpHost && (
                  <>
                    <Button
                      type="button"
                      variant="outline"
                      className="w-full justify-center gap-2 font-medium"
                      onClick={handlePasskeyLoginClick}
                      disabled={submitting}
                    >
                      <Fingerprint className="h-4 w-4 text-primary" />
                      {t("passkey_btn")}
                    </Button>
                    <Button
                      type="button"
                      variant="outline"
                      className="w-full justify-center gap-2 font-medium"
                      onClick={() => switchTab("totp")}
                      disabled={submitting}
                    >
                      <Smartphone className="h-4 w-4 text-primary" />
                      {t("totp_login_toggle")}
                    </Button>
                    {passwordEnabled && (
                      <Button
                        type="button"
                        variant="outline"
                        className="w-full justify-center gap-2 border-destructive/40 font-medium text-destructive hover:bg-destructive/10"
                        onClick={() => switchTab("password")}
                        disabled={submitting}
                      >
                        <KeyRound className="h-4 w-4" />
                        {t("password_login_toggle")}
                      </Button>
                    )}
                    {!teamMode && (
                      <Button
                        type="button"
                        variant="outline"
                        className="w-full justify-center gap-2 font-medium"
                        onClick={() => switchTab("bind")}
                        disabled={submitting}
                      >
                        <KeyRound className="h-4 w-4 text-muted-foreground" />
                        {t("tab_bind_btn")}
                      </Button>
                    )}
                  </>
                )}
                {isOpHost && (
                  <>
                    <Button
                      type="button"
                      variant="outline"
                      className="w-full justify-center gap-2 font-medium"
                      onClick={() => switchTab("totp")}
                      disabled={submitting}
                    >
                      <Smartphone className="h-4 w-4 text-primary" />
                      {t("totp_login_toggle")}
                    </Button>
                    {passwordEnabled && (
                      <Button
                        type="button"
                        variant="outline"
                        className="w-full justify-center gap-2 border-destructive/40 font-medium text-destructive hover:bg-destructive/10"
                        onClick={() => switchTab("password")}
                        disabled={submitting}
                      >
                        <KeyRound className="h-4 w-4" />
                        {t("password_login_toggle")}
                      </Button>
                    )}
                    <Button
                      type="button"
                      variant="outline"
                      className="w-full justify-center gap-2 font-medium"
                      onClick={() => switchTab("op")}
                      disabled={submitting}
                    >
                      <ShieldCheck className="h-4 w-4 text-muted-foreground" />
                      {t("tab_op_btn")}
                    </Button>
                  </>
                )}
              </div>
              {!isOpHost && (
                <div className="pt-1 text-center">
                  <button
                    type="button"
                    onClick={() => switchTab("op")}
                    disabled={submitting}
                    className={cn(
                      "inline-flex items-center gap-1.5 text-xs text-muted-foreground underline-offset-4 transition-colors",
                      "hover:text-foreground hover:underline disabled:pointer-events-none disabled:opacity-50",
                    )}
                  >
                    <ShieldCheck className="h-3.5 w-3.5" aria-hidden="true" />
                    {t("tab_op_btn")}
                  </button>
                </div>
              )}
            </div>
          )}

          {activeTab === "totp" && (
            <form onSubmit={handleTOTPSubmit} className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor="totp-account">{t("totp_login_identifier")}</Label>
                <Input
                  id="totp-account"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  placeholder="owner"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  autoFocus
                  disabled={submitting}
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="totp-code">{t("totp_login_code")}</Label>
                <Input
                  id="totp-code"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  placeholder="123456"
                  value={totpCode}
                  onChange={(e) => setTotpCode(e.target.value)}
                  disabled={submitting}
                />
              </div>
              <InlineError message={error} />
              <Button type="submit" className="w-full" disabled={submitting || !email.trim() || !totpCode.trim()}>
                {submitting && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
                {t("totp_login_submit")}
              </Button>
              <Button type="button" variant="ghost" className="w-full" disabled={submitting} onClick={() => switchTab("main")}>
                {t("back_to_login")}
              </Button>
            </form>
          )}
          {activeTab === "password" && passwordEnabled && (
            <form onSubmit={handlePasswordSubmit} className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor="pw-account">{t("totp_login_identifier")}</Label>
                <Input
                  id="pw-account"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  placeholder="owner"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  autoFocus
                  disabled={submitting}
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="pw-secret">{t("password_login_input")}</Label>
                <Input
                  id="pw-secret"
                  type="password"
                  autoComplete="current-password"
                  value={ownerPassword}
                  onChange={(e) => setOwnerPassword(e.target.value)}
                  disabled={submitting}
                />
              </div>
              <InlineError message={error} />
              <Button type="submit" variant="destructive" className="w-full" disabled={submitting || !email.trim() || !ownerPassword}>
                {submitting && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
                {t("password_login_submit")}
              </Button>
              <Button type="button" variant="ghost" className="w-full" disabled={submitting} onClick={() => switchTab("main")}>
                {t("back_to_login")}
              </Button>
            </form>
          )}
          {activeTab === "bind" && (
            <form onSubmit={handleBindSubmit} className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor="bindCode">{t("bind_code")}</Label>
                <Input
                  id="bindCode"
                  placeholder={t("bind_code_placeholder")}
                  value={bindCode}
                  onChange={(e) => setBindCode(e.target.value)}
                  autoCapitalize="characters"
                  autoCorrect="off"
                  spellCheck={false}
                  autoFocus
                  disabled={submitting}
                  aria-invalid={error ? true : undefined}
                />
                <p className="text-[11px] text-muted-foreground/80 mt-1 leading-normal">
                  {t(joinAddr ? "bind_hint" : "bind_hint_no_address")}
                </p>
                {joinAddr && <CopyAddress address={joinAddr} />}
              </div>
              <InlineError message={error} />
              <Button
                type="submit"
                className="w-full"
                disabled={submitting || !bindCode.trim()}
              >
                {submitting ? (
                  <>
                    <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                    {t("binding")}
                  </>
                ) : (
                  <>
                    <KeyRound className="mr-2 h-4 w-4" />
                    {t("bind_btn")}
                  </>
                )}
              </Button>

              <div className="mt-4 text-center">
                <button
                  type="button"
                  onClick={() => switchTab("main")}
                  className="text-xs text-muted-foreground hover:text-primary transition-colors inline-flex items-center gap-1 font-medium"
                >
                  <span>←</span>
                  <span>{t("back_to_login")}</span>
                </button>
              </div>
            </form>
          )}

          {activeTab === "op" && !opRequestId && (
            <form onSubmit={handleOpStart} className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor="opEmail">{t("email_address")}</Label>
                <Input
                  id="opEmail"
                  type="email"
                  placeholder={t("email_placeholder")}
                  value={opEmail}
                  onChange={(e) => setOpEmail(e.target.value)}
                  autoComplete="email"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  autoFocus
                  disabled={submitting}
                  aria-invalid={error ? true : undefined}
                />
                <p className="text-[11px] text-muted-foreground/80 mt-1 leading-normal">
                  {t("op_hint")}
                </p>
              </div>
              <InlineError message={error} />
              <Button
                type="submit"
                className="w-full"
                disabled={submitting || !opEmail.trim()}
              >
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
                  onClick={() => switchTab("main")}
                  className="text-xs text-muted-foreground hover:text-primary transition-colors inline-flex items-center gap-1 font-medium"
                >
                  <span>←</span>
                  <span>{t("back_to_login")}</span>
                </button>
              </div>
            </form>
          )}

          {activeTab === "op" && opRequestId && (
            <form onSubmit={handleOpFinish} className="space-y-4">
              <div className="rounded-md border bg-muted/40 p-3 space-y-2">
                <p className="text-[11px] text-muted-foreground leading-normal">
                  {t("op_approve_hint")}
                </p>
                <p className="font-mono text-xs break-all select-all">
                  /felis web op approve {opRequestId}
                </p>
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
                    <p className="text-[11px] text-emerald-600 dark:text-emerald-400 leading-normal">
                      {t("op_approved")}
                    </p>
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
                  onChange={(e) => setOpCode(e.target.value)}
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
                <Button type="button" className="w-full" disabled={submitting} onClick={() => void handleOpStart()}>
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
                <Button
                  type="submit"
                  className="w-full"
                  disabled={submitting || !opCode.trim() || !opApproved}
                >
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
                  onClick={() => {
                    setOpRequestId(null);
                    setOpDeadline(null);
                    setOpCode("");
                    switchTab("op");
                  }}
                  className="text-xs text-muted-foreground hover:text-primary transition-colors inline-flex items-center gap-1 font-medium"
                >
                  <span>←</span>
                  <span>{t("op_restart")}</span>
                </button>
              </div>
            </form>
          )}
        </CardContent>
      </Card>
    </AuthLayout>
  );
}

function NoOwnerNotice({ onBound }: { onBound: () => void }) {
  const { t } = useTranslation("auth");
  const [checking, setChecking] = useState(false);
  const [result, setResult] = useState<string | null>(null);

  async function recheck() {
    if (checking) return;
    setChecking(true);
    setResult(null);
    try {
      const res = await api.authOwnerStatus();
      if (res.owner_bound) {
        onBound();
        return;
      }
      setResult(t("no_owner_still_unbound"));
    } catch (err) {
      setResult(humanizeError(err));
    }
    setChecking(false);
  }

  const steps = [
    <>
      <p>{t("no_owner_step_setup")}</p>
      <code className="mt-1.5 inline-block select-all rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
        sudo felis setup
      </code>
    </>,
    <p>{t("no_owner_step_link")}</p>,
  ];

  return (
    <AuthLayout title={t("no_owner_title")} subtitle={t("no_owner_subtitle")}>
      <Card>
        <CardContent className="space-y-5 pt-6 text-sm">
          <p className="text-muted-foreground leading-relaxed">{t("no_owner_intro")}</p>
          <ol className="space-y-4">
            {steps.map((step, i) => (
              <li key={i} className="flex gap-3">
                <span
                  aria-hidden
                  className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary/10 text-[11px] font-semibold text-primary"
                >
                  {i + 1}
                </span>
                <div className="min-w-0 flex-1 leading-relaxed">{step}</div>
              </li>
            ))}
          </ol>
          <div className="space-y-2">
            <Button
              type="button"
              variant="outline"
              className="w-full justify-center gap-2 font-medium"
              onClick={() => void recheck()}
              disabled={checking}
            >
              {checking ? (
                <>
                  <Loader2 className="h-4 w-4 animate-spin" />
                  {t("no_owner_rechecking")}
                </>
              ) : (
                <>
                  <RefreshCw className="h-4 w-4 text-muted-foreground" />
                  {t("no_owner_recheck")}
                </>
              )}
            </Button>
            {result && (
              <p role="status" className="text-center text-xs text-muted-foreground leading-normal">
                {result}
              </p>
            )}
          </div>
        </CardContent>
      </Card>
    </AuthLayout>
  );
}
