import { type ReactNode, useEffect, useState } from "react";
import { CheckCircle2, Fingerprint, KeyRound, Mail, Smartphone } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { MessageLine } from "@/components/MessageLine";
import type { SetupState } from "@/lib/api";
import { useConfig } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import { EmailVerifyStep, PasskeyStep } from "./SetupSteps";
import { setupTextKey } from "./setupWizard.utils";
import type { ReportDirty } from "./useStepLeave";
import { OwnerPasswordForm } from "@/components/OwnerPasswordForm";
import { TOTPEnrollPane } from "@/components/TOTPEnrollPane";

type AuthMethodId = "passkey" | "totp" | "email" | "password";

interface MethodTabDef {
  id: AuthMethodId;
  icon: typeof Fingerprint;
  title: string;
  spec: string;
  badgeText: string;
  badgeVariant: "default" | "muted";
}

// Keep detail panels mounted with both hidden attribute and Tailwind hidden class so switching tabs preserves in-progress input.
function MethodPanel({ active, children }: { active: boolean; children: ReactNode }) {
  return (
    <div role="tabpanel" hidden={!active} className={cn("space-y-4", !active && "hidden")}>
      {children}
    </div>
  );
}

function defaultSetupAuthMethod(passkeyAvailable: boolean, showTotp: boolean, showEmail: boolean): AuthMethodId {
  if (passkeyAvailable) return "passkey";
  if (showTotp) return "totp";
  if (showEmail) return "email";
  return "passkey";
}

function passkeyTabBadge(bound: boolean, available: boolean): { textKey: string; variant: "default" | "muted" } {
  if (bound) return { textKey: "setup_factor_bound", variant: "default" };
  if (!available) return { textKey: "setup_passkey_needs_domain", variant: "muted" };
  return { textKey: "setup_factor_recommended", variant: "muted" };
}

function totpTabBadge(bound: boolean, passkeyAvailable: boolean): { textKey: string; variant: "default" | "muted" } {
  if (bound) return { textKey: "setup_factor_bound", variant: "default" };
  if (!passkeyAvailable) return { textKey: "setup_factor_recommended", variant: "muted" };
  return { textKey: "setup_totp_badge", variant: "muted" };
}

export function SetupAuthCard({
  state,
  onUpdated,
  onDirty,
}: {
  state: SetupState;
  onUpdated: () => Promise<void>;
  onDirty?: ReportDirty;
}) {
  const { t } = useTranslation("auth");
  const nano = Boolean(useConfig()?.nano);
  const [passwordDraft, setPasswordDraft] = useState(false);
  const [totpDraft, setTotpDraft] = useState(false);
  const dirty = passwordDraft || (totpDraft && !state.has_totp);
  useEffect(() => {
    onDirty?.("auth", dirty);
  }, [onDirty, dirty]);

  const hasOtherFactor = state.has_passkey || Boolean(state.has_totp) || state.email_verified;
  const passkeyAvailable = state.passkey_available !== false;
  const showTotp = state.totp_available !== false;
  const showEmail = state.mail_available;
  const showPassword = state.role === "owner";
  const [selected, setSelected] = useState<AuthMethodId>(() =>
    defaultSetupAuthMethod(passkeyAvailable, showTotp, showEmail),
  );

  const passkeyBadge = passkeyTabBadge(state.has_passkey, passkeyAvailable);
  const totpBadge = totpTabBadge(Boolean(state.has_totp), passkeyAvailable);
  const tabs: MethodTabDef[] = [
    {
      id: "passkey",
      icon: Fingerprint,
      title: t("setup_passkey_option"),
      spec: t("setup_passkey_short_spec"),
      badgeText: t(passkeyBadge.textKey),
      badgeVariant: passkeyBadge.variant,
    },
  ];
  if (showTotp) {
    tabs.push({
      id: "totp",
      icon: Smartphone,
      title: t("setup_totp_title"),
      spec: t("setup_totp_short_spec"),
      badgeText: t(totpBadge.textKey),
      badgeVariant: totpBadge.variant,
    });
  }
  if (showEmail) {
    tabs.push({
      id: "email",
      icon: Mail,
      title: t("setup_email_option"),
      spec: t("setup_email_short_spec"),
      badgeText: state.email_verified ? t("setup_factor_bound") : t("setup_factor_optional"),
      badgeVariant: state.email_verified ? "default" : "muted",
    });
  }
  if (showPassword) {
    tabs.push({
      id: "password",
      icon: KeyRound,
      title: t("setup_password_title"),
      spec: t("setup_password_short_spec"),
      badgeText: state.has_password ? t("setup_factor_bound") : t("setup_factor_optional"),
      badgeVariant: state.has_password ? "default" : "muted",
    });
  }

  const activeMethod: AuthMethodId = tabs.some((item) => item.id === selected) ? selected : "passkey";
  const gridCols = tabs.length === 3 ? "sm:grid-cols-3" : "sm:grid-cols-2";

  function renderPasskeyMethod() {
    if (state.has_passkey) {
      return (
        <p className="flex items-center gap-1.5 text-xs text-primary">
          <CheckCircle2 className="h-3.5 w-3.5" />
          {t("setup_passkey_bound_desc")}
        </p>
      );
    }
    if (!passkeyAvailable) {
      return (
        <p className="text-xs leading-relaxed text-muted-foreground">
          {t(setupTextKey("setup_passkey_unavailable_desc", state.role, nano))}
        </p>
      );
    }
    return <PasskeyStep role={state.role} onEnrolled={onUpdated} compact />;
  }

  return (
    <div className="space-y-4">
      {!state.setup_required && (
        <MessageLine kind="success" message={t("setup_auth_ready_hint")} />
      )}

      <div role="tablist" className={cn("grid gap-3", gridCols)}>
        {tabs.map((item) => {
          const Icon = item.icon;
          const isActive = activeMethod === item.id;
          return (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={isActive}
              onClick={() => setSelected(item.id)}
              className={cn(
                "flex flex-col gap-1.5 rounded-lg border p-3 text-left transition-colors",
                isActive ? "border-primary/50 bg-primary/5" : "border-border bg-card/40 hover:bg-muted/40",
              )}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="flex min-w-0 items-center gap-1.5 text-xs font-semibold text-foreground">
                  <Icon className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
                  <span className="truncate">{item.title}</span>
                </span>
                <Badge variant={item.badgeVariant} className="shrink-0 px-1.5 py-0 text-[10px] font-normal">
                  {item.badgeText}
                </Badge>
              </div>
              <span className="text-[11px] leading-snug text-muted-foreground">{item.spec}</span>
            </button>
          );
        })}
      </div>

      <div className="rounded-lg border border-border bg-card/40 p-5">
        <MethodPanel active={activeMethod === "passkey"}>
          {renderPasskeyMethod()}
        </MethodPanel>

        {showTotp && (
          <MethodPanel active={activeMethod === "totp"}>
            {state.has_totp ? (
              <p className="flex items-center gap-1.5 text-xs text-primary">
                <CheckCircle2 className="h-3.5 w-3.5" />
                {t("setup_totp_desc")}
              </p>
            ) : (
              <div className="space-y-4">
                <p className="text-xs leading-relaxed text-muted-foreground">{t("setup_totp_desc")}</p>
                <TOTPEnrollPane onEnrolled={onUpdated} onRecheck={onUpdated} onDraftChange={setTotpDraft} />
              </div>
            )}
          </MethodPanel>
        )}

        {showEmail && (
          <MethodPanel active={activeMethod === "email"}>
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
            <OwnerPasswordForm
              enabled={Boolean(state.has_password)}
              canRemove={hasOtherFactor}
              onChanged={onUpdated}
              onDraftChange={setPasswordDraft}
            />
          </MethodPanel>
        )}
      </div>
    </div>
  );
}
