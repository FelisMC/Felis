import { type ReactNode, useState, type FormEvent } from "react";
import {
  CheckCircle2,
  Copy,
  Fingerprint,
  KeyRound,
  Loader2,
  Mail,
  ShieldAlert,
  Smartphone,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { TotpQrButton } from "@/components/TotpQrButton";
import { api, humanizeError, type SetupState } from "@/lib/api";
import { cn } from "@/lib/utils";
import { EmailVerifyStep, PasskeyStep } from "./SetupSteps";

type AuthMethodId = "passkey" | "totp" | "email" | "password";

interface MethodTabDef {
  id: AuthMethodId;
  icon: typeof Fingerprint;
  title: string;
  badgeText: string;
  badgeVariant: "default" | "muted" | "destructive";
  danger?: boolean;
}

// Keep detail panels mounted with both hidden attribute and Tailwind hidden class so switching tabs preserves in-progress input.
function MethodPanel({ active, children }: { active: boolean; children: ReactNode }) {
  return (
    <div role="tabpanel" hidden={!active} className={cn("space-y-4", !active && "hidden")}>
      {children}
    </div>
  );
}

function TOTPEnrollPane({ onEnrolled }: { onEnrolled: () => Promise<void> }) {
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

  function copySecret() {
    if (!pending) return;
    void navigator.clipboard?.writeText(pending.secret);
    setCopied(true);
    setTimeout(() => setCopied(false), 1800);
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
          <div className="space-y-2 rounded-md bg-muted/60 p-3.5">
            <p className="text-xs font-medium text-foreground">{t("setup_totp_secret_label")}</p>
            <div className="flex flex-wrap items-center gap-2">
              <code className="min-w-0 flex-1 break-all rounded bg-background px-2.5 py-1.5 font-mono text-xs">
                {pending.secret}
              </code>
              <TotpQrButton uri={pending.otpauth_uri} secret={pending.secret} />
              <Button type="button" variant="outline" size="sm" onClick={copySecret}>
                <Copy className="mr-1 h-3.5 w-3.5" />
                {copied ? t("setup_totp_copied") : t("setup_totp_copy")}
              </Button>
            </div>
            <p className="break-all font-mono text-[11px] text-muted-foreground">{pending.otpauth_uri}</p>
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

function EmergencyPasswordPane({
  enabled,
  canDisable,
  onChanged,
}: {
  enabled: boolean;
  canDisable: boolean;
  onChanged: () => Promise<void>;
}) {
  const { t } = useTranslation("auth");
  const [ack, setAck] = useState(false);
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function enable(e: FormEvent) {
    e.preventDefault();
    if (busy || !ack || password.length < 12 || password !== confirm) return;
    setBusy(true);
    setError(null);
    try {
      await api.ownerPasswordSet(password, true);
      setPassword("");
      setConfirm("");
      setAck(false);
      await onChanged();
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function disable() {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.ownerPasswordDisable();
      await onChanged();
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setBusy(false);
    }
  }

  if (enabled) {
    return (
      <div className="space-y-3 rounded-lg border border-destructive/50 bg-destructive/5 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-sm font-medium text-destructive">
            <ShieldAlert className="h-4 w-4" aria-hidden="true" />
            {t("setup_password_enabled_title")}
          </div>
          <Badge variant="destructive">{t("setup_password_high_risk")}</Badge>
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_password_enabled_desc")}</p>
        {canDisable && (
          <Button type="button" variant="destructive" size="sm" disabled={busy} onClick={() => void disable()}>
            {busy && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />}
            {t("setup_password_disable")}
          </Button>
        )}
        <InlineError message={error} />
      </div>
    );
  }

  return (
    <form onSubmit={enable} className="space-y-3.5">
      <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_password_collapsed_desc")}</p>
      <div role="alert" className="space-y-1 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs text-destructive">
        <p className="font-medium">{t("setup_password_warn_1")}</p>
        <p>{t("setup_password_warn_2")}</p>
        <p>{t("setup_password_warn_3")}</p>
      </div>
      <label className="flex items-start gap-2.5 text-xs leading-relaxed text-foreground">
        <Checkbox checked={ack} onChange={(e) => setAck(e.target.checked)} />
        <span>{t("setup_password_ack")}</span>
      </label>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="space-y-1.5">
          <Label htmlFor="setup-owner-password">{t("setup_password_input")}</Label>
          <Input
            id="setup-owner-password"
            type="password"
            autoComplete="new-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            disabled={busy}
          />
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="setup-owner-password-confirm">{t("setup_password_confirm")}</Label>
          <Input
            id="setup-owner-password-confirm"
            type="password"
            autoComplete="new-password"
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
            disabled={busy}
          />
        </div>
      </div>
      <p className="text-xs text-muted-foreground">{t("setup_password_policy")}</p>
      {confirm !== "" && password !== confirm && <InlineError message={t("setup_password_mismatch")} />}
      <InlineError message={error} />
      <Button type="submit" variant="destructive" size="sm" disabled={busy || !ack || password.length < 12 || password !== confirm}>
        {busy && <Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />}
        {t("setup_password_submit")}
      </Button>
    </form>
  );
}

export function SetupAuthCard({
  state,
  onUpdated,
}: {
  state: SetupState;
  onUpdated: () => Promise<void>;
}) {
  const { t } = useTranslation("auth");
  const [selected, setSelected] = useState<AuthMethodId>("passkey");

  const hasOtherFactor = state.has_passkey || Boolean(state.has_totp) || state.email_verified;
  const showTotp = state.totp_available !== false;
  const showEmail = state.mail_available;
  const showPassword = state.role === "owner";

  const primaryTabs: MethodTabDef[] = [
    {
      id: "passkey",
      icon: Fingerprint,
      title: t("setup_passkey_option"),
      badgeText: state.has_passkey ? t("setup_factor_bound") : t("setup_factor_recommended"),
      badgeVariant: state.has_passkey ? "default" : "muted",
    },
  ];
  if (showTotp) {
    primaryTabs.push({
      id: "totp",
      icon: Smartphone,
      title: t("setup_totp_title"),
      badgeText: state.has_totp ? t("setup_factor_bound") : t("setup_totp_badge"),
      badgeVariant: state.has_totp ? "default" : "muted",
    });
  }
  if (showEmail) {
    primaryTabs.push({
      id: "email",
      icon: Mail,
      title: t("setup_email_option"),
      badgeText: state.email_verified ? t("setup_factor_bound") : t("setup_factor_optional"),
      badgeVariant: state.email_verified ? "default" : "muted",
    });
  }

  const passwordTab: MethodTabDef = {
    id: "password",
    icon: KeyRound,
    title: t("setup_password_title"),
    badgeText: state.has_password ? t("setup_password_high_risk") : t("setup_password_not_recommended"),
    badgeVariant: "destructive",
    danger: true,
  };

  const availableIds = new Set<AuthMethodId>(primaryTabs.map((item) => item.id));
  if (showPassword) availableIds.add("password");
  const activeMethod: AuthMethodId = availableIds.has(selected) ? selected : "passkey";

  function renderTabButton(item: MethodTabDef) {
    const Icon = item.icon;
    const isActive = activeMethod === item.id;
    const activeRing = item.danger
      ? "border-destructive/50 bg-destructive/10 text-foreground"
      : "border-primary/40 bg-primary/5 text-foreground";
    return (
      <button
        key={item.id}
        type="button"
        role="tab"
        aria-selected={isActive}
        onClick={() => setSelected(item.id)}
        className={cn(
          "flex w-full items-center justify-between gap-2 rounded-lg border px-3 py-2.5 text-left text-xs font-medium transition-colors",
          isActive ? activeRing : "border-border/70 bg-card/60 text-muted-foreground hover:bg-muted/50 hover:text-foreground",
        )}
      >
        <span className="flex min-w-0 items-center gap-2">
          <Icon className={cn("h-4 w-4 shrink-0", item.danger ? "text-destructive" : "text-primary")} aria-hidden="true" />
          <span className="truncate">{item.title}</span>
        </span>
        <Badge variant={item.badgeVariant} className="shrink-0 px-1.5 py-0 text-[10px] font-normal">
          {item.badgeText}
        </Badge>
      </button>
    );
  }

  return (
    <Card>
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-2">
        <CardTitle className="flex items-center gap-2">
          <Fingerprint className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("setup_auth_card_title")}
        </CardTitle>
        <Badge variant={state.setup_required ? "muted" : "default"}>
          {state.setup_required ? t("setup_auth_pending") : t("setup_auth_ready")}
        </Badge>
      </CardHeader>
      <CardContent className="space-y-4">
        <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_auth_card_desc")}</p>
        {!state.setup_required && (
          <MessageLine kind="success" message={t("setup_auth_ready_hint")} />
        )}

        <div className="grid gap-5 lg:grid-cols-[270px_minmax(0,1fr)] lg:items-start">
          <div role="tablist" aria-orientation="vertical" className="space-y-2">
            {primaryTabs.map(renderTabButton)}
            {showPassword && (
              <div className="border-t border-border/70 pt-2">
                {renderTabButton(passwordTab)}
              </div>
            )}
          </div>

          <div className="rounded-lg border border-border bg-background/40 p-5">
            <MethodPanel active={activeMethod === "passkey"}>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="flex items-center gap-2 text-sm font-medium">
                  <Fingerprint className="h-4 w-4 text-primary" aria-hidden="true" />
                  {t("setup_passkey_option")}
                </span>
                <Badge variant={state.has_passkey ? "default" : "muted"}>
                  {state.has_passkey ? t("setup_factor_bound") : t("setup_factor_recommended")}
                </Badge>
              </div>
              {state.has_passkey ? (
                <p className="flex items-center gap-1.5 text-xs text-primary">
                  <CheckCircle2 className="h-3.5 w-3.5" />
                  {t("setup_passkey_bound_desc")}
                </p>
              ) : (
                <PasskeyStep onEnrolled={onUpdated} compact />
              )}
            </MethodPanel>

            {showTotp && (
              <MethodPanel active={activeMethod === "totp"}>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="flex items-center gap-2 text-sm font-medium">
                    <Smartphone className="h-4 w-4 text-primary" aria-hidden="true" />
                    {t("setup_totp_title")}
                  </span>
                  <Badge variant={state.has_totp ? "default" : "muted"}>
                    {state.has_totp ? t("setup_factor_bound") : t("setup_totp_badge")}
                  </Badge>
                </div>
                {state.has_totp ? (
                  <p className="flex items-center gap-1.5 text-xs text-primary">
                    <CheckCircle2 className="h-3.5 w-3.5" />
                    {t("setup_totp_desc")}
                  </p>
                ) : (
                  <TOTPEnrollPane onEnrolled={onUpdated} />
                )}
              </MethodPanel>
            )}

            {showEmail && (
              <MethodPanel active={activeMethod === "email"}>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="flex items-center gap-2 text-sm font-medium">
                    <Mail className="h-4 w-4 text-primary" aria-hidden="true" />
                    {t("setup_email_option")}
                  </span>
                  <Badge variant={state.email_verified ? "default" : "muted"}>
                    {state.email_verified ? t("setup_factor_bound") : t("setup_factor_optional")}
                  </Badge>
                </div>
                {state.email_verified ? (
                  <p className="flex items-center gap-1.5 text-xs text-primary">
                    <CheckCircle2 className="h-3.5 w-3.5" />
                    {state.email}
                  </p>
                ) : (
                  <EmailVerifyStep initialEmail={state.email} onVerified={onUpdated} compact />
                )}
              </MethodPanel>
            )}

            {showPassword && (
              <MethodPanel active={activeMethod === "password"}>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="flex items-center gap-2 text-sm font-medium">
                    <KeyRound className="h-4 w-4 text-destructive" aria-hidden="true" />
                    {t("setup_password_title")}
                  </span>
                  <Badge variant="destructive">
                    {state.has_password ? t("setup_password_high_risk") : t("setup_password_not_recommended")}
                  </Badge>
                </div>
                <EmergencyPasswordPane
                  enabled={Boolean(state.has_password)}
                  canDisable={hasOtherFactor}
                  onChanged={onUpdated}
                />
              </MethodPanel>
            )}
          </div>
        </div>
      </CardContent>
    </Card>
  );
}
