import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { MessageLine } from "@/components/MessageLine";
import { overviewErrorText } from "@/pages/admin/platform/hostConfig.utils";
import { api, type SetupState } from "@/lib/api";
import { JobStatus } from "@/lib/domain";
import { useAsync, useConfig, usePolling } from "@/lib/hooks";
import { SetupAccessForm } from "./SetupAccessForm";
import { SetupAuthCard } from "./SetupAuthCard";
import { SetupMailForm } from "./SetupMailForm";
import { SetupModeForm } from "./SetupModeForm";
import { SetupStorageForm } from "./SetupStorageForm";
import { BlockingBanner, SetupShell, StepPanel } from "./SetupWizardChrome";
import { FULL_STEPS, NANO_STEPS, safeNewAdminURL } from "./setupWizard.utils";

function NanoSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const navigate = useNavigate();
  const [index, setIndex] = useState(0);
  const [mailSkipped, setMailSkipped] = useState(false);
  const activeStep = NANO_STEPS[index].id;

  return (
    <SetupShell
      steps={NANO_STEPS}
      activeIndex={index}
      state={state}
      blocked={false}
      showSettingsButton={false}
      onSelect={setIndex}
      onPrev={() => setIndex((i) => Math.max(0, i - 1))}
      onNext={() => setIndex((i) => Math.min(NANO_STEPS.length - 1, i + 1))}
      onFinish={() => navigate("/", { replace: true })}
      onSettings={() => navigate("/", { replace: true })}
    >
      <StepPanel active={activeStep === "mail"}>
        <SetupMailForm skipped={mailSkipped} onSkipChange={setMailSkipped} onSaved={() => void onStateUpdated()} />
      </StepPanel>
      <StepPanel active={activeStep === "auth"}>
        <SetupAuthCard state={state} onUpdated={onStateUpdated} />
      </StepPanel>
    </SetupShell>
  );
}

function FullSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const navigate = useNavigate();
  const [index, setIndex] = useState(0);
  const [mailSkipped, setMailSkipped] = useState(false);
  const activeStep = FULL_STEPS[index].id;

  const overview = useAsync(api.hostOverview, []);
  const overviewError = overviewErrorText(overview);
  const tasks = useAsync(api.nodeTasks, [], { coalesce: true });
  const taskErrStatus = (tasks.error as { status?: number } | null)?.status;
  useEffect(() => {
    if (taskErrStatus === 401) navigate("/login", { replace: true });
    else if (taskErrStatus === 403) navigate("/", { replace: true });
  }, [taskErrStatus, navigate]);

  const activeTask = tasks.data?.tasks.find((item) => item.state === JobStatus.Running);
  const disconnected =
    tasks.error != null && (taskErrStatus === undefined || taskErrStatus === 0 || taskErrStatus >= 500);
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
      steps={FULL_STEPS}
      activeIndex={index}
      state={state}
      blocked={blocked}
      showSettingsButton
      banner={<BlockingBanner activeTask={activeTask} disconnected={disconnected} newAdminURL={newAdminURL} />}
      onSelect={setIndex}
      onPrev={() => setIndex((i) => Math.max(0, i - 1))}
      onNext={() => setIndex((i) => Math.min(FULL_STEPS.length - 1, i + 1))}
      onFinish={() => navigate("/", { replace: true })}
      onSettings={() => navigate("/admin/platform?tab=access", { replace: true })}
    >
      {overviewError && (
        <div className="mb-4">
          <MessageLine kind="error" message={overviewError} />
        </div>
      )}

      <StepPanel active={activeStep === "access"}>
        <SetupAccessForm
          overview={overview}
          state={state}
          onGoToAuth={() => setIndex(FULL_STEPS.findIndex((step) => step.id === "auth"))}
        />
      </StepPanel>

      <StepPanel active={activeStep === "storage"}>
        <SetupStorageForm overview={overview} />
      </StepPanel>

      <StepPanel active={activeStep === "mode"}>
        <SetupModeForm />
      </StepPanel>

      <StepPanel active={activeStep === "mail"}>
        <SetupMailForm skipped={mailSkipped} onSkipChange={setMailSkipped} onSaved={() => void onStateUpdated()} />
      </StepPanel>

      <StepPanel active={activeStep === "auth"}>
        <SetupAuthCard state={state} onUpdated={onStateUpdated} />
      </StepPanel>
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
