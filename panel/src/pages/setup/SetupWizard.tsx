import { Fragment, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import {
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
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

interface WizardStepDef {
  id: WizardStepId;
  icon: typeof Globe2;
  optional: boolean;
}

const DNS_HOST = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/i;

const FULL_STEPS: WizardStepDef[] = [
  { id: "access", icon: Globe2, optional: true },
  { id: "mail", icon: Mail, optional: true },
  { id: "storage", icon: HardDriveUpload, optional: true },
  { id: "mode", icon: Stethoscope, optional: true },
  { id: "auth", icon: Fingerprint, optional: false },
];

const NANO_STEPS: WizardStepDef[] = [
  { id: "mail", icon: Mail, optional: true },
  { id: "auth", icon: Fingerprint, optional: false },
];

const STEP_BUTTON_STYLES: Record<StepVisualState, string> = {
  active: "border-primary bg-primary/10 text-foreground shadow-xs",
  done: "border-border bg-card text-foreground hover:bg-muted/60",
  pending: "border-border/70 bg-card/50 text-muted-foreground hover:bg-muted/60",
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

function Stepper({
  steps,
  activeIndex,
  blocked,
  onSelect,
}: {
  steps: WizardStepDef[];
  activeIndex: number;
  blocked: boolean;
  onSelect: (index: number) => void;
}) {
  const { t } = useTranslation("auth");
  return (
    <nav aria-label={t("setup_wizard_steps")} className="flex flex-wrap items-center gap-1.5">
      {steps.map(({ id, icon: Icon, optional }, i) => {
        const visual = stepVisualState(i, activeIndex);
        const active = visual === "active";
        const done = visual === "done";
        return (
          <Fragment key={id}>
            <button
              type="button"
              disabled={blocked && !active}
              aria-current={active ? "step" : undefined}
              onClick={() => onSelect(i)}
              className={cn(
                "inline-flex flex-1 min-w-[140px] items-center justify-between gap-2 rounded-lg border px-3 py-2 text-left text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50",
                STEP_BUTTON_STYLES[visual],
              )}
            >
              <span className="flex min-w-0 items-center gap-1.5">
                {done ? (
                  <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
                ) : (
                  <Icon className={cn("h-3.5 w-3.5 shrink-0", active && "text-primary")} aria-hidden="true" />
                )}
                <span className="truncate">
                  {i + 1}. {t(`setup_wizard_${id}`)}
                </span>
              </span>
              <Badge
                variant={optional ? "muted" : "default"}
                className="shrink-0 px-1.5 py-0 text-[10px] font-normal"
              >
                {t(optional ? "setup_wizard_optional_tag" : "setup_wizard_required_tag")}
              </Badge>
            </button>
            {i < steps.length - 1 && (
              <ChevronRight className="hidden h-4 w-4 shrink-0 text-muted-foreground/70 sm:block" aria-hidden="true" />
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
        className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-4 py-2.5 text-xs text-foreground"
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
      className="flex flex-wrap items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-4 py-2.5 text-xs text-foreground"
    >
      <Loader2 className="h-4 w-4 shrink-0 animate-spin text-amber-600 dark:text-amber-400" aria-hidden="true" />
      <span className="font-medium">{t("auth:setup_wizard_blocking", { action, stage })}</span>
      <span className="text-muted-foreground">{t("auth:setup_wizard_blocking_hint")}</span>
    </div>
  );
}

function StatusHeader({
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
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/25 bg-primary/5 px-3.5 py-2">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <CheckCircle2 className="h-4 w-4 shrink-0 text-primary" />
        <span className="font-medium text-foreground">
          {setupRequired ? t("setup_wizard_header_pending") : t("setup_done_title")}
        </span>
        <span className="hidden text-muted-foreground md:inline">· {t("setup_wizard_subtitle")}</span>
      </div>
      {setupRequired ? (
        <Button variant="outline" size="sm" className="h-7 text-xs" disabled={blocked} onClick={onJumpAuth}>
          {t("setup_wizard_jump_auth")}
        </Button>
      ) : (
        <Button variant="outline" size="sm" className="h-7 text-xs" disabled={blocked} onClick={onDashboard}>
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
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <StatusHeader
        setupRequired={state.setup_required}
        blocked={false}
        onDashboard={() => navigate("/", { replace: true })}
        onJumpAuth={() => setIndex(NANO_STEPS.length - 1)}
      />
      <Stepper steps={NANO_STEPS} activeIndex={index} blocked={false} onSelect={setIndex} />

      <div className="min-h-0 flex-1 overflow-y-auto pr-0.5">
        <div hidden={activeStep !== "mail"} className={activeStep === "mail" ? undefined : "hidden"}>
          <MailSettingsCard />
        </div>
        <div hidden={activeStep !== "auth"} className={activeStep === "auth" ? undefined : "hidden"}>
          <SetupAuthCard state={state} onUpdated={onStateUpdated} />
        </div>
      </div>

      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-border pt-3">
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
      </div>
    </div>
  );
}

function FullSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const { t } = useTranslation("auth");
  const navigate = useNavigate();
  const [index, setIndex] = useState(0);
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
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <StatusHeader
        setupRequired={state.setup_required}
        blocked={blocked}
        onDashboard={() => navigate("/", { replace: true })}
        onJumpAuth={() => setIndex(FULL_STEPS.length - 1)}
      />
      <BlockingBanner activeTask={activeTask} disconnected={disconnected} newAdminURL={newAdminURL} />
      <Stepper steps={FULL_STEPS} activeIndex={index} blocked={blocked} onSelect={setIndex} />

      {overviewError && <MessageLine kind="error" message={overviewError} />}

      {/* Keep step panels mounted with hidden so switching steps never discards unsaved inputs or open dialogs. */}
      <div className="min-h-0 flex-1 overflow-y-auto pr-0.5">
        <div hidden={activeStep !== "access"} className={activeStep === "access" ? undefined : "hidden"}>
          <AccessCard overview={overview} />
        </div>
        <div hidden={activeStep !== "mail"} className={activeStep === "mail" ? undefined : "hidden"}>
          <MailSettingsCard />
        </div>
        <div hidden={activeStep !== "storage"} className={activeStep === "storage" ? undefined : "hidden"}>
          <div className="grid gap-4 lg:grid-cols-2 lg:items-start">
            <StorageCard overview={overview} />
            <OffsiteCard overview={overview} />
          </div>
        </div>
        <div hidden={activeStep !== "mode"} className={activeStep === "mode" ? undefined : "hidden"}>
          <div className="grid gap-4 lg:grid-cols-2 lg:items-start">
            <PlatformModeCard />
            <DoctorCard />
          </div>
        </div>
        <div hidden={activeStep !== "auth"} className={activeStep === "auth" ? undefined : "hidden"}>
          <SetupAuthCard state={state} onUpdated={onStateUpdated} />
        </div>
      </div>

      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-border pt-3">
        <div>
          {!isFirst && (
            <Button variant="outline" disabled={blocked} onClick={() => setIndex((i) => Math.max(0, i - 1))}>
              <ArrowLeft className="mr-1.5 h-4 w-4" />
              {t("setup_wizard_prev")}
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
                {t("setup_goto_settings")}
              </Button>
              <Button disabled={blocked || state.setup_required} onClick={() => navigate("/", { replace: true })}>
                {t("setup_wizard_finish")}
              </Button>
            </>
          ) : (
            <Button disabled={blocked} onClick={() => setIndex((i) => Math.min(FULL_STEPS.length - 1, i + 1))}>
              {t("setup_wizard_next")}
              <ArrowRight className="ml-1.5 h-4 w-4" />
            </Button>
          )}
        </div>
      </div>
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
