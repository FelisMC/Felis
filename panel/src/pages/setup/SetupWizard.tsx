import { type ReactNode, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import {
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
  ExternalLink,
  Fingerprint,
  Globe2,
  HardDriveUpload,
  Loader2,
  Mail,
  Settings2,
  Stethoscope,
  WifiOff,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { BrandLogo } from "@/components/BrandLogo";
import { PoweredBy } from "@/components/PoweredBy";
import { ConfigBanner } from "@/components/RuntimeStatus";
import { MailSettingsCard } from "@/components/MailSettingsCard";
import { PlatformModeCard } from "@/components/PlatformModeCard";
import { AccessCard, StorageCard, useOverviewError } from "@/pages/admin/platform/HostConfigCards";
import { OffsiteCard } from "@/pages/admin/maintenance/OffsiteCard";
import { DoctorCard } from "@/pages/admin/maintenance/DiagnosticsCards";
import { MessageLine } from "@/components/MessageLine";
import { api, type SetupState } from "@/lib/api";
import { useBranding } from "@/lib/branding";
import { JobStatus } from "@/lib/domain";
import { useAsync, useConfig, usePolling } from "@/lib/hooks";
import type { NodeControlTask } from "@/lib/types";
import { cn } from "@/lib/utils";
import { SetupAuthCard } from "./SetupAuthCard";

type WizardStepId = "access" | "mail" | "storage" | "mode" | "doctor" | "auth";
type StorageTab = "uploads" | "offsite";

interface WizardStepDef {
  id: WizardStepId;
  icon: typeof Globe2;
  required: boolean;
}

const DNS_HOST = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/i;

const FULL_STEPS: WizardStepDef[] = [
  { id: "access", icon: Globe2, required: false },
  { id: "mail", icon: Mail, required: false },
  { id: "storage", icon: HardDriveUpload, required: false },
  { id: "mode", icon: Settings2, required: false },
  { id: "doctor", icon: Stethoscope, required: false },
  { id: "auth", icon: Fingerprint, required: true },
];

const NANO_STEPS: WizardStepDef[] = [
  { id: "mail", icon: Mail, required: false },
  { id: "auth", icon: Fingerprint, required: true },
];

function safeNewAdminURL(adminHost: string, mode: string | undefined): string | null {
  const host = adminHost.trim().toLowerCase();
  const currentHost = typeof window !== "undefined" ? window.location.hostname.toLowerCase() : "";
  if (!host || !DNS_HOST.test(host) || !currentHost || host === currentHost || mode === "local") {
    return null;
  }
  return `https://${host}/setup`;
}

// Keep step panels mounted with both hidden attribute and Tailwind hidden class so display utilities never leak inactive steps.
function StepPanel({ active, children }: { active: boolean; children: ReactNode }) {
  return (
    <div hidden={!active} className={cn(!active && "hidden")}>
      {children}
    </div>
  );
}

function SubTabs<T extends string>({
  value,
  options,
  onChange,
}: {
  value: T;
  options: readonly { id: T; label: string }[];
  onChange: (next: T) => void;
}) {
  return (
    <div role="tablist" className="mb-4 inline-flex items-center gap-1 rounded-lg border border-border/80 bg-muted/30 p-1">
      {options.map((opt) => {
        const selected = opt.id === value;
        return (
          <button
            key={opt.id}
            type="button"
            role="tab"
            aria-selected={selected}
            onClick={() => onChange(opt.id)}
            className={cn(
              "rounded-md px-3 py-1.5 text-xs font-medium transition-colors",
              selected ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground",
            )}
          >
            {opt.label}
          </button>
        );
      })}
    </div>
  );
}

function BlockingBanner({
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
        className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-destructive/40 bg-destructive/10 px-6 py-2.5 text-xs text-foreground"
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
      className="flex shrink-0 flex-wrap items-center gap-2 border-b border-amber-500/40 bg-amber-500/10 px-6 py-2.5 text-xs text-foreground"
    >
      <Loader2 className="h-4 w-4 shrink-0 animate-spin text-amber-600 dark:text-amber-400" aria-hidden="true" />
      <span className="font-medium">{t("auth:setup_wizard_blocking", { action, stage })}</span>
      <span className="text-muted-foreground">{t("auth:setup_wizard_blocking_hint")}</span>
    </div>
  );
}

function SetupSidebar({
  steps,
  activeIndex,
  state,
  blocked,
  showSettingsButton,
  onSelect,
  onFinish,
  onSettings,
}: {
  steps: WizardStepDef[];
  activeIndex: number;
  state: SetupState;
  blocked: boolean;
  showSettingsButton: boolean;
  onSelect: (index: number) => void;
  onFinish: () => void;
  onSettings: () => void;
}) {
  const { t } = useTranslation("auth");
  const optionalSteps = steps.map((step, i) => ({ step, i })).filter(({ step }) => !step.required);
  const requiredSteps = steps.map((step, i) => ({ step, i })).filter(({ step }) => step.required);

  function renderNavItem(step: WizardStepDef, i: number) {
    const Icon = step.icon;
    const active = i === activeIndex;
    const authReady = step.required && !state.setup_required;
    return (
      <button
        key={step.id}
        type="button"
        disabled={blocked && !active}
        aria-current={active ? "step" : undefined}
        onClick={() => onSelect(i)}
        className={cn(
          "flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-2 text-left text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50",
          active ? "bg-accent text-foreground" : "text-muted-foreground hover:bg-muted/60 hover:text-foreground",
        )}
      >
        <span className="flex min-w-0 items-center gap-2.5">
          {authReady ? (
            <CheckCircle2 className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
          ) : (
            <Icon className={cn("h-4 w-4 shrink-0", active && "text-primary")} aria-hidden="true" />
          )}
          <span className="truncate">{t(`setup_wizard_${step.id}`)}</span>
        </span>
        {step.required && (
          <Badge variant={authReady ? "default" : "muted"} className="shrink-0 px-1.5 py-0 text-[10px] font-normal">
            {authReady ? t("setup_auth_ready") : t("setup_auth_pending")}
          </Badge>
        )}
      </button>
    );
  }

  return (
    <aside className="flex w-full shrink-0 flex-col border-b border-border/80 bg-card/35 lg:w-64 lg:border-b-0 lg:border-r xl:w-72">
      <div className="flex items-center gap-3 border-b border-border/70 px-5 py-4">
        <span className="inline-flex items-center justify-center overflow-hidden rounded-lg border border-border/80 bg-white p-0.5 shadow-sm">
          <BrandLogo size={26} />
        </span>
        <div className="min-w-0">
          <h1 className="truncate text-sm font-semibold tracking-tight text-foreground">{t("setup_title")}</h1>
          <p className="truncate text-xs text-muted-foreground">{t("setup_welcome", { name: state.username })}</p>
        </div>
      </div>

      <nav aria-label={t("setup_wizard_steps")} className="flex-1 space-y-5 overflow-y-auto px-3 py-4">
        <div className="space-y-1">
          <p className="px-2.5 pb-1 text-[11px] font-medium text-muted-foreground">{t("setup_nav_optional_group")}</p>
          {optionalSteps.map(({ step, i }) => renderNavItem(step, i))}
        </div>
        <div className="space-y-1">
          <p className="px-2.5 pb-1 text-[11px] font-medium text-muted-foreground">{t("setup_nav_required_group")}</p>
          {requiredSteps.map(({ step, i }) => renderNavItem(step, i))}
        </div>
      </nav>

      <div className="space-y-2.5 border-t border-border/70 p-4">
        <p className="text-[11px] leading-relaxed text-muted-foreground">
          {state.setup_required ? t("setup_wizard_header_pending") : t("setup_done_title")}
        </p>
        <Button className="w-full" disabled={blocked || state.setup_required} onClick={onFinish}>
          {t("setup_wizard_finish")}
        </Button>
        {showSettingsButton && !state.setup_required && (
          <Button variant="outline" size="sm" className="w-full" disabled={blocked} onClick={onSettings}>
            <Settings2 className="mr-1.5 h-3.5 w-3.5" />
            {t("setup_goto_settings")}
          </Button>
        )}
        <div className="pt-1 text-center">
          <PoweredBy className="text-[11px]" />
        </div>
      </div>
    </aside>
  );
}

function StepNavFooter({
  index,
  total,
  blocked,
  onPrev,
  onNext,
}: {
  index: number;
  total: number;
  blocked: boolean;
  onPrev: () => void;
  onNext: () => void;
}) {
  const { t } = useTranslation("auth");
  const isFirst = index === 0;
  const isLast = index === total - 1;
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-4">
      <div>
        {!isFirst && (
          <Button variant="outline" size="sm" disabled={blocked} onClick={onPrev}>
            <ArrowLeft className="mr-1.5 h-3.5 w-3.5" />
            {t("setup_wizard_prev")}
          </Button>
        )}
      </div>
      <div>
        {!isLast && (
          <Button variant="outline" size="sm" disabled={blocked} onClick={onNext}>
            {t("setup_wizard_next")}
            <ArrowRight className="ml-1.5 h-3.5 w-3.5" />
          </Button>
        )}
      </div>
    </div>
  );
}

function SetupShell({
  sidebar,
  banner,
  activeStep,
  children,
}: {
  sidebar: ReactNode;
  banner?: ReactNode;
  activeStep: WizardStepId;
  children: ReactNode;
}) {
  const { t, i18n } = useTranslation("auth");
  const { name, notice } = useBranding();
  const title = t("setup_title");

  useEffect(() => {
    document.documentElement.lang = i18n.language;
    document.title = title === name ? name : `${title} · ${name}`;
  }, [name, i18n.language, title]);

  return (
    <div className="flex min-h-screen flex-col bg-background lg:h-screen lg:flex-row lg:overflow-hidden">
      {sidebar}
      <main className="flex min-w-0 flex-1 flex-col lg:overflow-y-auto">
        <ConfigBanner className="rounded-none border-x-0 border-t-0 border-b" />
        {notice && (
          <p className="shrink-0 whitespace-pre-wrap break-words border-b border-border/70 bg-muted/15 px-6 py-2 text-xs leading-relaxed text-muted-foreground">
            {notice}
          </p>
        )}
        {banner}
        <div className="mx-auto w-full max-w-4xl space-y-5 px-5 py-6 lg:px-10 lg:py-8">
          <div className="space-y-1">
            <h2 className="text-lg font-semibold tracking-tight text-foreground">
              {t(`setup_wizard_${activeStep}`)}
            </h2>
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t(`setup_step_desc_${activeStep}`)}
            </p>
          </div>
          {children}
        </div>
      </main>
    </div>
  );
}

function NanoSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const navigate = useNavigate();
  const [index, setIndex] = useState(0);
  const activeStep = NANO_STEPS[index].id;

  return (
    <SetupShell
      activeStep={activeStep}
      sidebar={
        <SetupSidebar
          steps={NANO_STEPS}
          activeIndex={index}
          state={state}
          blocked={false}
          showSettingsButton={false}
          onSelect={setIndex}
          onFinish={() => navigate("/", { replace: true })}
          onSettings={() => navigate("/", { replace: true })}
        />
      }
    >
      <StepPanel active={activeStep === "mail"}>
        <MailSettingsCard />
      </StepPanel>
      <StepPanel active={activeStep === "auth"}>
        <SetupAuthCard state={state} onUpdated={onStateUpdated} />
      </StepPanel>
      <StepNavFooter
        index={index}
        total={NANO_STEPS.length}
        blocked={false}
        onPrev={() => setIndex((i) => Math.max(0, i - 1))}
        onNext={() => setIndex((i) => Math.min(NANO_STEPS.length - 1, i + 1))}
      />
    </SetupShell>
  );
}

function FullSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const { t } = useTranslation(["auth", "admin"]);
  const navigate = useNavigate();
  const [index, setIndex] = useState(0);
  const [storageTab, setStorageTab] = useState<StorageTab>("uploads");
  const activeStep = FULL_STEPS[index].id;

  const overview = useAsync(api.hostOverview, []);
  const overviewError = useOverviewError(overview);
  const tasks = useAsync(api.nodeTasks, [], { coalesce: true });
  const taskErrStatus = (tasks.error as { status?: number } | null)?.status;
  useEffect(() => {
    if (taskErrStatus === 401) navigate("/login", { replace: true });
    else if (taskErrStatus === 403) navigate("/", { replace: true });
  }, [taskErrStatus, navigate]);

  const activeTask = tasks.data?.tasks.find((item) => item.state === JobStatus.Running);
  const disconnected = tasks.error != null && (taskErrStatus === undefined || taskErrStatus === 0 || taskErrStatus >= 500);
  // Lock step transitions while a host task runs or the control plane reconnects so frontend and backend stay in sync.
  const blocked = Boolean(activeTask) || disconnected;

  usePolling(
    () => {
      tasks.reload();
      if (disconnected || activeTask) overview.reload();
    },
    blocked ? 2000 : 15000,
  );

  const newAdminURL = safeNewAdminURL(
    overview.data?.connection?.adminHost ?? "",
    overview.data?.connection?.mode,
  );

  return (
    <SetupShell
      activeStep={activeStep}
      banner={<BlockingBanner activeTask={activeTask} disconnected={disconnected} newAdminURL={newAdminURL} />}
      sidebar={
        <SetupSidebar
          steps={FULL_STEPS}
          activeIndex={index}
          state={state}
          blocked={blocked}
          showSettingsButton
          onSelect={setIndex}
          onFinish={() => navigate("/", { replace: true })}
          onSettings={() => navigate("/admin/platform?tab=access", { replace: true })}
        />
      }
    >
      {overviewError && <MessageLine kind="error" message={overviewError} />}

      <StepPanel active={activeStep === "access"}>
        <AccessCard overview={overview} />
      </StepPanel>

      <StepPanel active={activeStep === "mail"}>
        <MailSettingsCard />
      </StepPanel>

      <StepPanel active={activeStep === "storage"}>
        <SubTabs
          value={storageTab}
          onChange={setStorageTab}
          options={[
            { id: "uploads", label: t("admin:storage_title") },
            { id: "offsite", label: t("admin:offsite_title") },
          ]}
        />
        <StepPanel active={storageTab === "uploads"}>
          <StorageCard overview={overview} />
        </StepPanel>
        <StepPanel active={storageTab === "offsite"}>
          <OffsiteCard overview={overview} />
        </StepPanel>
      </StepPanel>

      <StepPanel active={activeStep === "mode"}>
        <PlatformModeCard />
      </StepPanel>

      <StepPanel active={activeStep === "doctor"}>
        <DoctorCard />
      </StepPanel>

      <StepPanel active={activeStep === "auth"}>
        <SetupAuthCard state={state} onUpdated={onStateUpdated} />
      </StepPanel>

      <StepNavFooter
        index={index}
        total={FULL_STEPS.length}
        blocked={blocked}
        onPrev={() => setIndex((i) => Math.max(0, i - 1))}
        onNext={() => setIndex((i) => Math.min(FULL_STEPS.length - 1, i + 1))}
      />
    </SetupShell>
  );
}

export function SetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const nano = Boolean(useConfig()?.nano);
  return nano ? (
    <NanoSetupWizard state={state} onStateUpdated={onStateUpdated} />
  ) : (
    <FullSetupWizard state={state} onStateUpdated={onStateUpdated} />
  );
}
