import { type ReactNode, useEffect, useState } from "react";
import { CheckCircle2, Fingerprint, KeyRound, Mail, Smartphone } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { MessageLine } from "@/components/MessageLine";
import type { SetupState } from "@/lib/api";
import { useConfig } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import { EmailVerifyStep, PasskeyStep } from "./SetupSteps";
import { passkeyUsable, setupTextKey } from "./setupWizard.utils";
import type { ReportDirty } from "./useStepLeave";
import { OwnerPasswordForm } from "@/components/OwnerPasswordForm";
import { TOTPEnrollPane } from "@/components/TOTPEnrollPane";

type AuthMethodId = "passkey" | "totp" | "email" | "password";

interface MethodTabDef {
  id: AuthMethodId;
  icon: typeof Fingerprint;
  title: string;
  spec: string;
  enabled: boolean;
}

// Keep detail panels mounted with both hidden attribute and Tailwind hidden class so switching tabs preserves in-progress input.
function MethodPanel({ active, children }: { active: boolean; children: ReactNode }) {
  return (
    <div role="tabpanel" hidden={!active} className={cn("space-y-4", !active && "hidden")}>
      {children}
    </div>
  );
}

function tabBadgeKey(tab: MethodTabDef, first: boolean, passkeyAvailable: boolean): string | null {
  if (tab.enabled) return "setup_factor_bound";
  if (tab.id === "passkey" && !passkeyAvailable) return "setup_passkey_needs_domain";
  return first ? "setup_factor_recommended" : null;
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
  const passkeyAvailable = passkeyUsable(state);
  const showTotp = state.totp_available !== false;
  const showEmail = state.mail_available;
  const showPassword = state.role === "owner";

  const passkeyTab: MethodTabDef = {
    id: "passkey",
    icon: Fingerprint,
    title: t("setup_passkey_option"),
    spec: t("setup_passkey_short_spec"),
    enabled: state.has_passkey,
  };
  const otherTabs: MethodTabDef[] = [];
  if (showTotp) {
    otherTabs.push({
      id: "totp",
      icon: Smartphone,
      title: t("setup_totp_title"),
      spec: t("setup_totp_short_spec"),
      enabled: Boolean(state.has_totp),
    });
  }
  if (showEmail) {
    otherTabs.push({
      id: "email",
      icon: Mail,
      title: t("setup_email_option"),
      spec: t("setup_email_short_spec"),
      enabled: state.email_verified,
    });
  }
  if (showPassword) {
    otherTabs.push({
      id: "password",
      icon: KeyRound,
      title: t("setup_password_title"),
      spec: t("setup_password_short_spec"),
      enabled: Boolean(state.has_password),
    });
  }
  const tabs = passkeyAvailable ? [passkeyTab, ...otherTabs] : [...otherTabs, passkeyTab];

  const [selected, setSelected] = useState<AuthMethodId>(tabs[0].id);
  const activeMethod: AuthMethodId = tabs.some((item) => item.id === selected) ? selected : tabs[0].id;
  const gridCols = tabs.length === 3 ? "sm:grid-cols-3" : "sm:grid-cols-2";

  function renderPasskeyMethod() {
    if (state.has_passkey) {
      return (
        <p className="flex items-start gap-1.5 text-xs text-primary">
          <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0" />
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
    return <PasskeyStep role={state.role} onEnrolled={onUpdated} />;
  }

  return (
    <div className="space-y-4">
      {!state.setup_required && (
        <MessageLine kind="success" message={t("setup_auth_ready_hint", { name: state.username })} />
      )}

      <div role="tablist" className={cn("grid gap-3", gridCols)}>
        {tabs.map((item, i) => {
          const Icon = item.icon;
          const isActive = activeMethod === item.id;
          const badgeKey = tabBadgeKey(item, i === 0, passkeyAvailable);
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
              <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
                <span className="flex min-w-0 items-center gap-1.5 text-xs font-semibold text-foreground">
                  <Icon className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
                  <span className="truncate">{item.title}</span>
                </span>
                {badgeKey && (
                  <Badge
                    variant={item.enabled ? "default" : "muted"}
                    className="shrink-0 px-1.5 py-0 text-[10px] font-normal"
                  >
                    {t(badgeKey)}
                  </Badge>
                )}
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
                {t("setup_totp_bound_desc")}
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
              <EmailVerifyStep initialEmail={state.email} onVerified={onUpdated} />
            )}
          </MethodPanel>
        )}

        {showPassword && (
          <MethodPanel active={activeMethod === "password"}>
            <OwnerPasswordForm
              username={state.username}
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
