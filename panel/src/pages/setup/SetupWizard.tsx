import { Fragment, type ReactNode, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import {
  ArrowLeft,
  ArrowRight,
  Check,
  ChevronRight,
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
import { MailSettingsCard } from "@/components/MailSettingsCard";
import { PlatformModeCard } from "@/components/PlatformModeCard";
import { AccessCard, StorageCard, useOverviewError } from "@/pages/admin/platform/HostConfigCards";
import { OffsiteCard } from "@/pages/admin/maintenance/OffsiteCard";
import { DoctorCard } from "@/pages/admin/maintenance/DiagnosticsCards";
import { MessageLine } from "@/components/MessageLine";
import { api, type SetupState } from "@/lib/api";
import { JobStatus } from "@/lib/domain";
import { useAsync, useConfig, usePolling } from "@/lib/hooks";
import type { NodeControlTask } from "@/lib/types";
import { cn } from "@/lib/utils";
import { SetupAuthCard } from "./SetupAuthCard";

type WizardStepId = "access" | "mail" | "storage" | "mode" | "auth";
type StepVisualState = "active" | "done" | "pending";
type StorageTab = "uploads" | "offsite";
type ModeTab = "mode" | "doctor";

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
  { id: "mode", icon: Stethoscope, required: false },
  { id: "auth", icon: Fingerprint, required: true },
];

const NANO_STEPS: WizardStepDef[] = [
  { id: "mail", icon: Mail, required: false },
  { id: "auth", icon: Fingerprint, required: true },
];

const STEP_TEXT_STYLES: Record<StepVisualState, string> = {
  active: "bg-background text-foreground shadow-xs ring-1 ring-primary/40",
  done: "text-foreground/85 hover:bg-muted/60",
  pending: "text-muted-foreground hover:bg-muted/50 hover:text-foreground",
};

const STEP_INDEX_STYLES: Record<StepVisualState, string> = {
  active: "bg-primary text-primary-foreground",
  done: "bg-primary/15 text-primary",
  pending: "bg-muted text-muted-foreground",
};

function stepVisualState(index: number, activeIndex: number): StepVisualState {
  if (index === activeIndex) return "active";
  if (index < activeIndex) return "done";
  return "pending";
}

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

function Stepper({
  steps,
  activeIndex,
  blocked,
  authReady,
  onSelect,
}: {
  steps: WizardStepDef[];
  activeIndex: number;
  blocked: boolean;
  authReady: boolean;
  onSelect: (index: number) => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <nav
      aria-label={t("setup_wizard_steps")}
      className="flex shrink-0 flex-wrap items-center gap-1 border-b border-border/70 bg-muted/10 px-6 py-2.5"
    >
      {steps.map(({ id, required }, i) => {
        const visual = stepVisualState(i, activeIndex);
        const active = visual === "active";
        const done = visual === "done";
        const showRequiredBadge = required && !authReady;
        return (
          <Fragment key={id}>
            <button
              type="button"
              disabled={blocked && !active}
              aria-current={active ? "step" : undefined}
              onClick={() => onSelect(i)}
              className={cn(
                "inline-flex flex-1 min-w-[120px] items-center justify-center gap-2 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50",
                STEP_TEXT_STYLES[visual],
              )}
            >
              <span
                className={cn(
                  "inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[10px] font-semibold",
                  STEP_INDEX_STYLES[visual],
                )}
              >
                {done ? <Check className="h-2.5 w-2.5" aria-hidden="true" /> : i + 1}
              </span>
              <span className="truncate">{t(`setup_wizard_${id}`)}</span>
              {showRequiredBadge && (
                <Badge variant="default" className="shrink-0 px-1.5 py-0 text-[10px] font-normal">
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

function StatusRow({
  setupRequired,
  blocked,
  onDashboard,
  onJumpAuth,
}: {
  setupRequired: boolean;
  blocked: boolean;
  onDashboard: () => void;
  onJumpAuth: () => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border/60 bg-background/60 px-6 py-2 text-xs text-muted-foreground">
      <span>{setupRequired ? t("setup_wizard_header_pending") : t("setup_done_title")}</span>
      {setupRequired ? (
        <Button variant="ghost" size="sm" className="h-6 px-2 text-xs text-foreground" disabled={blocked} onClick={onJumpAuth}>
          {t("setup_wizard_jump_auth")}
          <ArrowRight className="ml-1 h-3.5 w-3.5" />
        </Button>
      ) : (
        <Button variant="outline" size="sm" className="h-6 text-xs" disabled={blocked} onClick={onDashboard}>
          {t("setup_goto_dashboard")}
        </Button>
      )}
    </div>
  );
}

function NanoSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const { t } = useTranslation("auth");
  const navigate = useNavigate();
  const [index, setIndex] = useState(0);
  const activeStep = NANO_STEPS[index].id;
  const isFirst = index === 0;
  const isLast = index === NANO_STEPS.length - 1;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Stepper
        steps={NANO_STEPS}
        activeIndex={index}
        blocked={false}
        authReady={!state.setup_required}
        onSelect={setIndex}
      />
      <StatusRow
        setupRequired={state.setup_required}
        blocked={false}
        onDashboard={() => navigate("/", { replace: true })}
        onJumpAuth={() => setIndex(NANO_STEPS.length - 1)}
      />

      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">
        <StepPanel active={activeStep === "mail"}>
          <MailSettingsCard />
        </StepPanel>
        <StepPanel active={activeStep === "auth"}>
          <SetupAuthCard state={state} onUpdated={onStateUpdated} />
        </StepPanel>
      </div>

      <footer className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-border/70 bg-muted/20 px-6 py-3">
        <div>
          {!isFirst && (
            <Button variant="outline" onClick={() => setIndex((i) => Math.max(0, i - 1))}>
              <ArrowLeft className="mr-1.5 h-4 w-4" />
              {t("setup_wizard_prev")}
            </Button>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {isLast ? (
            <Button disabled={state.setup_required} onClick={() => navigate("/", { replace: true })}>
              {t("setup_wizard_finish")}
            </Button>
          ) : (
            <Button onClick={() => setIndex((i) => Math.min(NANO_STEPS.length - 1, i + 1))}>
              {t("setup_wizard_next")}
              <ArrowRight className="ml-1.5 h-4 w-4" />
            </Button>
          )}
        </div>
      </footer>
    </div>
  );
}

function FullSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const { t } = useTranslation(["auth", "admin"]);
  const navigate = useNavigate();
  const [index, setIndex] = useState(0);
  const [storageTab, setStorageTab] = useState<StorageTab>("uploads");
  const [modeTab, setModeTab] = useState<ModeTab>("mode");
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
  const isFirst = index === 0;
  const isLast = index === FULL_STEPS.length - 1;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Stepper
        steps={FULL_STEPS}
        activeIndex={index}
        blocked={blocked}
        authReady={!state.setup_required}
        onSelect={setIndex}
      />
      <StatusRow
        setupRequired={state.setup_required}
        blocked={blocked}
        onDashboard={() => navigate("/", { replace: true })}
        onJumpAuth={() => setIndex(FULL_STEPS.length - 1)}
      />
      <BlockingBanner activeTask={activeTask} disconnected={disconnected} newAdminURL={newAdminURL} />

      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">
        {overviewError && (
          <div className="mb-4">
            <MessageLine kind="error" message={overviewError} />
          </div>
        )}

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
          <SubTabs
            value={modeTab}
            onChange={setModeTab}
            options={[
              { id: "mode", label: t("admin:platform_mode_title") },
              { id: "doctor", label: t("admin:doctor_title") },
            ]}
          />
          <StepPanel active={modeTab === "mode"}>
            <PlatformModeCard />
          </StepPanel>
          <StepPanel active={modeTab === "doctor"}>
            <DoctorCard />
          </StepPanel>
        </StepPanel>

        <StepPanel active={activeStep === "auth"}>
          <SetupAuthCard state={state} onUpdated={onStateUpdated} />
        </StepPanel>
      </div>

      <footer className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-border/70 bg-muted/20 px-6 py-3">
        <div>
          {!isFirst && (
            <Button variant="outline" disabled={blocked} onClick={() => setIndex((i) => Math.max(0, i - 1))}>
              <ArrowLeft className="mr-1.5 h-4 w-4" />
              {t("auth:setup_wizard_prev")}
            </Button>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {isLast ? (
            <>
              <Button
                variant="outline"
                disabled={blocked || state.setup_required}
                onClick={() => navigate("/admin/platform?tab=access", { replace: true })}
              >
                <Settings2 className="mr-1.5 h-4 w-4" />
                {t("auth:setup_goto_settings")}
              </Button>
              <Button disabled={blocked || state.setup_required} onClick={() => navigate("/", { replace: true })}>
                {t("auth:setup_wizard_finish")}
              </Button>
            </>
          ) : (
            <Button disabled={blocked} onClick={() => setIndex((i) => Math.min(FULL_STEPS.length - 1, i + 1))}>
              {t("auth:setup_wizard_next")}
              <ArrowRight className="ml-1.5 h-4 w-4" />
            </Button>
          )}
        </div>
      </footer>
    </div>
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
