import { useEffect, useState } from "react";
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

const DNS_HOST = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/i;

const FULL_STEPS: { id: WizardStepId; icon: typeof Globe2 }[] = [
  { id: "access", icon: Globe2 },
  { id: "mail", icon: Mail },
  { id: "storage", icon: HardDriveUpload },
  { id: "mode", icon: Stethoscope },
  { id: "auth", icon: Fingerprint },
];

const NANO_STEPS: { id: WizardStepId; icon: typeof Globe2 }[] = [
  { id: "mail", icon: Mail },
  { id: "auth", icon: Fingerprint },
];

const STEP_BUTTON_STYLES: Record<StepVisualState, string> = {
  active: "border-primary bg-primary/10 text-foreground",
  done: "border-border bg-card text-foreground hover:bg-muted/60",
  pending: "border-border bg-card/60 text-muted-foreground hover:bg-muted/60",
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
        className="space-y-2 rounded-lg border border-destructive/40 bg-destructive/10 px-4 py-3 text-sm text-foreground"
      >
        <div className="flex items-center gap-2 font-medium text-destructive">
          <WifiOff className="h-4 w-4 shrink-0" aria-hidden="true" />
          {t("auth:setup_wizard_disconnected_title")}
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">{t("auth:setup_wizard_disconnected_desc")}</p>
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
      className="flex flex-wrap items-center gap-2.5 rounded-lg border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-sm text-foreground"
    >
      <Loader2 className="h-4 w-4 shrink-0 animate-spin text-amber-600 dark:text-amber-400" aria-hidden="true" />
      <span className="font-medium">{t("auth:setup_wizard_blocking", { action, stage })}</span>
      <span className="text-xs text-muted-foreground">{t("auth:setup_wizard_blocking_hint")}</span>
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
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-primary/25 bg-primary/5 px-4 py-3">
      <div className="space-y-0.5">
        <div className="flex items-center gap-2 text-sm font-medium text-foreground">
          <CheckCircle2 className="h-4 w-4 text-primary" />
          {setupRequired ? t("setup_wizard_header_pending") : t("setup_done_title")}
        </div>
        <p className="text-xs text-muted-foreground">{t("setup_wizard_subtitle")}</p>
      </div>
      {setupRequired ? (
        <Button variant="outline" size="sm" disabled={blocked} onClick={onJumpAuth}>
          {t("setup_wizard_jump_auth")}
        </Button>
      ) : (
        <Button variant="outline" size="sm" disabled={blocked} onClick={onDashboard}>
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
    <div className="space-y-5">
      <StatusHeader
        setupRequired={state.setup_required}
        blocked={false}
        onDashboard={() => navigate("/", { replace: true })}
        onJumpAuth={() => setIndex(NANO_STEPS.length - 1)}
      />

      <nav aria-label={t("setup_wizard_steps")} className="grid gap-2 sm:grid-cols-2">
        {NANO_STEPS.map(({ id, icon: Icon }, i) => {
          const visual = stepVisualState(i, index);
          const active = visual === "active";
          return (
            <button
              key={id}
              type="button"
              aria-current={active ? "step" : undefined}
              onClick={() => setIndex(i)}
              className={cn(
                "flex items-center gap-2 rounded-lg border px-3 py-2 text-left text-xs font-medium transition-colors",
                STEP_BUTTON_STYLES[visual],
              )}
            >
              <Icon className={cn("h-3.5 w-3.5 shrink-0", active && "text-primary")} aria-hidden="true" />
              <span className="truncate">
                {i + 1}. {t(`setup_wizard_${id}`)}
              </span>
            </button>
          );
        })}
      </nav>

      <div hidden={activeStep !== "mail"}>
        <MailSettingsCard />
      </div>
      <div hidden={activeStep !== "auth"}>
        <SetupAuthCard state={state} onUpdated={onStateUpdated} />
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border pt-4">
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
    <div className="space-y-5">
      <StatusHeader
        setupRequired={state.setup_required}
        blocked={blocked}
        onDashboard={() => navigate("/", { replace: true })}
        onJumpAuth={() => setIndex(FULL_STEPS.length - 1)}
      />
      <BlockingBanner activeTask={activeTask} disconnected={disconnected} newAdminURL={newAdminURL} />

      <nav aria-label={t("setup_wizard_steps")} className="grid gap-2 sm:grid-cols-5">
        {FULL_STEPS.map(({ id, icon: Icon }, i) => {
          const visual = stepVisualState(i, index);
          const active = visual === "active";
          return (
            <button
              key={id}
              type="button"
              disabled={blocked && !active}
              aria-current={active ? "step" : undefined}
              onClick={() => setIndex(i)}
              className={cn(
                "flex items-center gap-2 rounded-lg border px-3 py-2 text-left text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50",
                STEP_BUTTON_STYLES[visual],
              )}
            >
              <Icon className={cn("h-3.5 w-3.5 shrink-0", active && "text-primary")} aria-hidden="true" />
              <span className="truncate">
                {i + 1}. {t(`setup_wizard_${id}`)}
              </span>
            </button>
          );
        })}
      </nav>

      {overviewError && <MessageLine kind="error" message={overviewError} />}

      {/* Keep step panels mounted with hidden so switching steps never discards unsaved inputs or open dialogs. */}
      <div hidden={activeStep !== "access"} className="space-y-5">
        <AccessCard overview={overview} />
      </div>
      <div hidden={activeStep !== "mail"} className="space-y-5">
        <MailSettingsCard />
      </div>
      <div hidden={activeStep !== "storage"} className="space-y-5">
        <StorageCard overview={overview} />
        <OffsiteCard overview={overview} />
      </div>
      <div hidden={activeStep !== "mode"} className="space-y-5">
        <PlatformModeCard />
        <DoctorCard />
      </div>
      <div hidden={activeStep !== "auth"} className="space-y-5">
        <SetupAuthCard state={state} onUpdated={onStateUpdated} />
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border pt-4">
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
