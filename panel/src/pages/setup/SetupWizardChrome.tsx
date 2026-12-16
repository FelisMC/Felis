import { Fragment, type ReactNode, useEffect } from "react";
import {
  ArrowLeft,
  ArrowRight,
  Check,
  ChevronRight,
  ExternalLink,
  Loader2,
  Settings2,
  WifiOff,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { BrandLogo } from "@/components/BrandLogo";
import { PoweredBy } from "@/components/PoweredBy";
import { ConfigBanner } from "@/components/RuntimeStatus";
import type { SetupState } from "@/lib/api";
import { useBranding } from "@/lib/branding";
import type { NodeControlTask } from "@/lib/types";
import { cn } from "@/lib/utils";

export type WizardStepId = "access" | "storage" | "mode" | "mail" | "auth";
type StepVisualState = "active" | "visited" | "pending";

export interface WizardStepDef {
  id: WizardStepId;
  required: boolean;
}

const DNS_HOST = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/i;

export const FULL_STEPS: WizardStepDef[] = [
  { id: "access", required: false },
  { id: "storage", required: false },
  { id: "mode", required: false },
  { id: "mail", required: false },
  { id: "auth", required: true },
];

export const NANO_STEPS: WizardStepDef[] = [
  { id: "mail", required: false },
  { id: "auth", required: true },
];

const STEP_BUTTON_STYLES: Record<StepVisualState, string> = {
  active: "bg-accent text-foreground",
  visited: "text-foreground/85 hover:bg-muted/60",
  pending: "text-muted-foreground hover:bg-muted/50 hover:text-foreground",
};

const STEP_INDEX_STYLES: Record<StepVisualState, string> = {
  active: "bg-primary text-primary-foreground",
  visited: "bg-muted text-foreground/80",
  pending: "bg-muted text-muted-foreground",
};

function stepVisualState(index: number, activeIndex: number): StepVisualState {
  if (index === activeIndex) return "active";
  if (index < activeIndex) return "visited";
  return "pending";
}

// Steps without a checkable outcome never show a tick.
function completedSteps(state: SetupState): Partial<Record<WizardStepId, boolean>> {
  return { mail: state.mail_available, auth: !state.setup_required };
}

export function safeNewAdminURL(adminHost: string, mode: string | undefined): string | null {
  const host = adminHost.trim().toLowerCase();
  const currentHost = typeof window !== "undefined" ? window.location.hostname.toLowerCase() : "";
  if (!host || !DNS_HOST.test(host) || !currentHost || host === currentHost || mode === "local") {
    return null;
  }
  return `https://${host}/setup`;
}

// Keep step panels mounted with both hidden attribute and Tailwind hidden class so display utilities never leak inactive steps.
export function StepPanel({ active, children }: { active: boolean; children: ReactNode }) {
  return (
    <div hidden={!active} className={cn(!active && "hidden")}>
      {children}
    </div>
  );
}

export function BlockingBanner({
  activeTask,
  disconnected,
  newAdminURL,
}: {
  activeTask: NodeControlTask | undefined;
  disconnected: boolean;
  newAdminURL: string | null;
}) {
  const { t } = useTranslation(["auth", "admin"]);

  if (disconnected) {
    return (
      <div
        role="alert"
        className="flex flex-wrap items-center justify-between gap-2 border-b border-destructive/40 bg-destructive/10 px-6 py-2.5 text-xs text-foreground"
      >
        <div className="space-y-0.5">
          <div className="flex items-center gap-2 font-medium text-destructive">
            <WifiOff className="h-4 w-4 shrink-0" aria-hidden="true" />
            {t("auth:setup_wizard_disconnected_title")}
          </div>
          <p className="text-muted-foreground">{t("auth:setup_wizard_disconnected_desc")}</p>
        </div>
        {newAdminURL && (
          <Button asChild variant="outline" size="sm">
            <a href={newAdminURL} rel="noopener noreferrer">
              <ExternalLink className="mr-1.5 h-3.5 w-3.5" />
              {t("auth:setup_wizard_open_new_host", { url: newAdminURL })}
            </a>
          </Button>
        )}
      </div>
    );
  }

  if (!activeTask) return null;

  const action = t(`admin:host_action_${activeTask.request.action}`, {
    defaultValue: t(`admin:node_control_${activeTask.request.action}`, { defaultValue: activeTask.request.action }),
  });
  const stage = t(`admin:host_stage_${activeTask.stage}`, {
    defaultValue: t(`admin:node_control_stage_${activeTask.stage}`, { defaultValue: activeTask.stage }),
  });

  return (
    <div
      role="status"
      className="flex flex-wrap items-center gap-2 border-b border-amber-500/40 bg-amber-500/10 px-6 py-2.5 text-xs text-foreground"
    >
      <Loader2 className="h-4 w-4 shrink-0 animate-spin text-amber-600 dark:text-amber-400" aria-hidden="true" />
      <span className="font-medium">{t("auth:setup_wizard_blocking", { action, stage })}</span>
      <span className="text-muted-foreground">{t("auth:setup_wizard_blocking_hint")}</span>
    </div>
  );
}

function TopStepper({
  steps,
  activeIndex,
  blocked,
  state,
  onSelect,
}: {
  steps: WizardStepDef[];
  activeIndex: number;
  blocked: boolean;
  state: SetupState;
  onSelect: (index: number) => void;
}) {
  const { t } = useTranslation("auth");
  const completed = completedSteps(state);
  return (
    <nav
      aria-label={t("setup_wizard_steps")}
      className="mx-auto flex w-full max-w-4xl flex-wrap items-center justify-center gap-1 px-5 py-1.5 lg:px-8"
    >
      {steps.map(({ id, required }, i) => {
        const visual = stepVisualState(i, activeIndex);
        const active = visual === "active";
        const done = completed[id] === true;
        const showRequired = required && state.setup_required;
        const label = t(`setup_wizard_${id}`);
        return (
          <Fragment key={id}>
            <button
              type="button"
              disabled={blocked && !active}
              aria-current={active ? "step" : undefined}
              aria-label={active ? undefined : label}
              title={active ? undefined : label}
              onClick={() => onSelect(i)}
              className={cn(
                "inline-flex items-center gap-2 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50",
                STEP_BUTTON_STYLES[visual],
              )}
            >
              <span
                className={cn(
                  "inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[10px] font-semibold",
                  done && !active ? "bg-primary/15 text-primary" : STEP_INDEX_STYLES[visual],
                )}
              >
                {done ? <Check className="h-2.5 w-2.5" aria-hidden="true" /> : i + 1}
              </span>
              <span className={cn(!active && "hidden sm:inline")}>{label}</span>
              {showRequired && (
                <Badge variant="default" className="px-1.5 py-0 text-[10px] font-normal">
                  {t("setup_wizard_required_tag")}
                </Badge>
              )}
            </button>
            {i < steps.length - 1 && (
              <ChevronRight className="hidden h-3.5 w-3.5 shrink-0 text-muted-foreground/50 sm:block" aria-hidden="true" />
            )}
          </Fragment>
        );
      })}
    </nav>
  );
}

export function SetupShell({
  steps,
  activeIndex,
  state,
  blocked,
  showSettingsButton,
  banner,
  onSelect,
  onPrev,
  onNext,
  onFinish,
  onSettings,
  children,
}: {
  steps: WizardStepDef[];
  activeIndex: number;
  state: SetupState;
  blocked: boolean;
  showSettingsButton: boolean;
  banner?: ReactNode;
  onSelect: (index: number) => void;
  onPrev: () => void;
  onNext: () => void;
  onFinish: () => void;
  onSettings: () => void;
  children: ReactNode;
}) {
  const { t, i18n } = useTranslation("auth");
  const { name, notice } = useBranding();
  const title = t("setup_title");
  const activeStep = steps[activeIndex].id;
  const isFirst = activeIndex === 0;
  const isLast = activeIndex === steps.length - 1;

  useEffect(() => {
    document.documentElement.lang = i18n.language;
    document.title = title === name ? name : `${title} · ${name}`;
  }, [name, i18n.language, title]);

  return (
    <div className="flex min-h-screen flex-col bg-background lg:h-screen lg:overflow-hidden">
      <ConfigBanner className="rounded-none border-x-0 border-t-0 border-b" />

      <header className="shrink-0 border-b border-border/80 bg-background/95">
        <div className="mx-auto flex w-full max-w-4xl flex-wrap items-center justify-between gap-3 px-5 py-2.5 lg:px-8">
          <div className="flex items-center gap-2.5">
            <span className="inline-flex items-center justify-center overflow-hidden rounded-lg border border-border/80 bg-white p-0.5 shadow-sm">
              <BrandLogo size={24} />
            </span>
            <h1 className="text-sm font-semibold tracking-tight text-foreground">{title}</h1>
            <span aria-hidden="true" className="text-xs text-muted-foreground/60">·</span>
            <span className="text-xs text-muted-foreground">{t("setup_welcome", { name: state.username })}</span>
          </div>
          <div className="flex items-center gap-2">
            {showSettingsButton && !state.setup_required && (
              <Button variant="outline" size="sm" disabled={blocked} onClick={onSettings}>
                <Settings2 className="mr-1.5 h-3.5 w-3.5" />
                {t("setup_goto_settings")}
              </Button>
            )}
            <Button size="sm" disabled={blocked || state.setup_required} onClick={onFinish}>
              {t("setup_wizard_finish")}
            </Button>
          </div>
        </div>
        <div className="border-t border-border/60 bg-muted/15">
          <TopStepper
            steps={steps}
            activeIndex={activeIndex}
            blocked={blocked}
            state={state}
            onSelect={onSelect}
          />
        </div>
      </header>

      {notice && (
        <p className="whitespace-pre-wrap break-words border-b border-border/70 bg-muted/15 px-6 py-2 text-center text-xs leading-relaxed text-muted-foreground">
          {notice}
        </p>
      )}
      {banner}

      <main className="mx-auto flex min-h-0 w-full max-w-4xl flex-1 flex-col px-5 py-4 lg:px-8 lg:py-5">
        <div className="mb-4 shrink-0 space-y-1 border-b border-border/70 pb-3">
          <h2 className="text-lg font-semibold tracking-tight text-foreground">
            {t(`setup_wizard_${activeStep}`)}
          </h2>
          <p className="text-xs leading-relaxed text-muted-foreground">
            {t(`setup_step_desc_${activeStep}`)}
          </p>
          {state.setup_required && activeStep !== "auth" && (
            <p className="text-[11px] text-muted-foreground">{t("setup_wizard_header_pending")}</p>
          )}
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto pr-0.5">{children}</div>

        <footer className="mt-4 flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-3">
          <div>
            {!isFirst && (
              <Button variant="outline" size="sm" disabled={blocked} onClick={onPrev}>
                <ArrowLeft className="mr-1.5 h-3.5 w-3.5" />
                {t("setup_wizard_prev")}
              </Button>
            )}
          </div>
          <div className="flex items-center gap-3">
            <PoweredBy className="text-[11px]" />
            {isLast ? (
              <Button size="sm" disabled={blocked || state.setup_required} onClick={onFinish}>
                {t("setup_wizard_finish")}
              </Button>
            ) : (
              <Button size="sm" disabled={blocked} onClick={onNext}>
                {t("setup_wizard_next")}
                <ArrowRight className="ml-1.5 h-3.5 w-3.5" />
              </Button>
            )}
          </div>
        </footer>
      </main>
    </div>
  );
}
