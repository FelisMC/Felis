import { useState } from "react";
import { useNavigate } from "react-router-dom";
import {
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
  ExternalLink,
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
import { api } from "@/lib/api";
import { JobStatus } from "@/lib/domain";
import { useAsync, useConfig, usePolling } from "@/lib/hooks";
import type { HostOverview, NodeControlTask } from "@/lib/types";
import type { AsyncState } from "@/lib/hooks";
import { cn } from "@/lib/utils";

type WizardStepId = "access" | "mail" | "storage" | "mode";

const FULL_STEPS: { id: WizardStepId; icon: typeof Globe2 }[] = [
  { id: "access", icon: Globe2 },
  { id: "mail", icon: Mail },
  { id: "storage", icon: HardDriveUpload },
  { id: "mode", icon: Stethoscope },
];

const NANO_STEPS: { id: WizardStepId; icon: typeof Globe2 }[] = [
  { id: "mail", icon: Mail },
];

function FullHostStep({ step, overview }: { step: WizardStepId; overview: AsyncState<HostOverview> }) {
  const overviewError = useOverviewError(overview);

  return (
    <div className="space-y-5">
      {overviewError && <MessageLine kind="error" message={overviewError} />}
      {step === "access" && <AccessCard overview={overview} />}
      {step === "mail" && <MailSettingsCard />}
      {step === "storage" && (
        <>
          <StorageCard overview={overview} />
          <OffsiteCard overview={overview} />
        </>
      )}
      {step === "mode" && (
        <>
          <PlatformModeCard />
          <DoctorCard />
        </>
      )}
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

export function SetupWizard() {
  const { t } = useTranslation("auth");
  const navigate = useNavigate();
  const nano = Boolean(useConfig()?.nano);
  const steps = nano ? NANO_STEPS : FULL_STEPS;
  const [index, setIndex] = useState(0);
  const activeIndex = Math.min(index, steps.length - 1);
  const activeStep = steps[activeIndex].id;

  const overview = useAsync(api.hostOverview, []);
  const tasks = useAsync(api.nodeTasks, [], { coalesce: true });
  const activeTask = nano ? undefined : tasks.data?.tasks.find((item) => item.state === JobStatus.Running);
  const disconnected = !nano && tasks.error != null;
  // Block step transitions while a host task runs or the control plane reconnects so frontend and backend stay in sync.
  const blocked = Boolean(activeTask) || disconnected;

  usePolling(
    () => {
      if (nano) return;
      tasks.reload();
      if (disconnected || activeTask) overview.reload();
    },
    blocked ? 2000 : 15000,
  );

  const adminHost = overview.data?.connection?.adminHost?.trim() ?? "";
  const currentHost = typeof window !== "undefined" ? window.location.hostname : "";
  const newAdminURL =
    adminHost && currentHost && adminHost !== currentHost && overview.data?.connection?.mode !== "local"
      ? `https://${adminHost}/setup`
      : null;

  const isFirst = activeIndex === 0;
  const isLast = activeIndex === steps.length - 1;

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-primary/25 bg-primary/5 px-4 py-3">
        <div className="space-y-0.5">
          <div className="flex items-center gap-2 text-sm font-medium text-foreground">
            <CheckCircle2 className="h-4 w-4 text-primary" />
            {t("setup_done_title")}
          </div>
          <p className="text-xs text-muted-foreground">{t("setup_wizard_subtitle")}</p>
        </div>
        <Button variant="outline" size="sm" disabled={blocked} onClick={() => navigate("/", { replace: true })}>
          {t("setup_goto_dashboard")}
        </Button>
      </div>

      <BlockingBanner activeTask={activeTask} disconnected={disconnected} newAdminURL={newAdminURL} />

      {steps.length > 1 && (
        <nav aria-label={t("setup_wizard_steps")} className="grid gap-2 sm:grid-cols-4">
          {steps.map(({ id, icon: Icon }, i) => {
            const active = i === activeIndex;
            const done = i < activeIndex;
            return (
              <button
                key={id}
                type="button"
                disabled={blocked && !active}
                aria-current={active ? "step" : undefined}
                onClick={() => setIndex(i)}
                className={cn(
                  "flex items-center gap-2 rounded-lg border px-3 py-2 text-left text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50",
                  active
                    ? "border-primary bg-primary/10 text-foreground"
                    : done
                      ? "border-border bg-card text-foreground hover:bg-muted/60"
                      : "border-border bg-card/60 text-muted-foreground hover:bg-muted/60",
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
      )}

      {nano ? <MailSettingsCard /> : <FullHostStep step={activeStep} overview={overview} />}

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
                disabled={blocked}
                onClick={() => navigate("/admin/platform?tab=access", { replace: true })}
              >
                <Settings2 className="mr-1.5 h-4 w-4" />
                {t("setup_goto_settings")}
              </Button>
              <Button disabled={blocked} onClick={() => navigate("/", { replace: true })}>
                {t("setup_wizard_finish")}
              </Button>
            </>
          ) : (
            <Button disabled={blocked} onClick={() => setIndex((i) => Math.min(steps.length - 1, i + 1))}>
              {t("setup_wizard_next")}
              <ArrowRight className="ml-1.5 h-4 w-4" />
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}
