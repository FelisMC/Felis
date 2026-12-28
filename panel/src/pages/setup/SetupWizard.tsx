import { useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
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
import { UnappliedChangesDialog } from "./UnappliedChangesDialog";
import { useStepLeave } from "./useStepLeave";

function NanoSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const navigate = useNavigate();
  const [index, setIndex] = useState(0);
  const [mailSkipped, setMailSkipped] = useState(!state.mail_available);
  const activeStep = NANO_STEPS[index].id;
  const { reportDirty, activeDirty, leaveStep, leaveWizard, pending, stay } = useStepLeave(activeStep);

  function goTo(next: number) {
    if (next !== index) leaveStep(() => setIndex(next));
  }

  return (
    <>
      <SetupShell
        steps={NANO_STEPS}
        activeIndex={index}
        state={state}
        blocked={false}
        unsaved={activeDirty}
        showSettingsButton={false}
        onSelect={goTo}
        onPrev={() => goTo(Math.max(0, index - 1))}
        onNext={() => goTo(Math.min(NANO_STEPS.length - 1, index + 1))}
        onFinish={() => leaveWizard(() => navigate("/", { replace: true }))}
        onSettings={() => leaveWizard(() => navigate("/", { replace: true }))}
      >
        <StepPanel active={activeStep === "auth"}>
          <SetupAuthCard state={state} onUpdated={onStateUpdated} onDirty={reportDirty} />
        </StepPanel>
        <StepPanel active={activeStep === "mail"}>
          <SetupMailForm
            skipped={mailSkipped}
            onSkipChange={setMailSkipped}
            onSaved={() => void onStateUpdated()}
            onDirty={reportDirty}
          />
        </StepPanel>
      </SetupShell>
      <UnappliedChangesDialog pending={pending} onStay={stay} />
    </>
  );
}

function FullSetupWizard({ state, onStateUpdated }: { state: SetupState; onStateUpdated: () => Promise<void> }) {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const [index, setIndex] = useState(() => Math.max(0, FULL_STEPS.findIndex((step) => step.id === searchParams.get("step"))));
  const [mailSkipped, setMailSkipped] = useState(!state.mail_available);
  const activeStep = FULL_STEPS[index].id;
  const { reportDirty, activeDirty, leaveStep, leaveWizard, pending, stay } = useStepLeave(activeStep);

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
      if (disconnected || activeTask || overview.error) overview.reload();
    },
    blocked ? 2000 : 15000,
  );

  const newAdminURL = safeNewAdminURL(
    overview.data?.connection?.adminHost ?? "",
    overview.data?.connection?.mode,
  );

  function goTo(next: number) {
    if (next !== index) leaveStep(() => setIndex(next));
  }

  return (
    <>
      <SetupShell
        steps={FULL_STEPS}
        activeIndex={index}
        state={state}
        blocked={blocked}
        unsaved={activeDirty}
        showSettingsButton
        banner={<BlockingBanner activeTask={activeTask} disconnected={disconnected} newAdminURL={newAdminURL} />}
        onSelect={goTo}
        onPrev={() => goTo(Math.max(0, index - 1))}
        onNext={() => goTo(Math.min(FULL_STEPS.length - 1, index + 1))}
        onFinish={() => leaveWizard(() => navigate("/", { replace: true }))}
        onSettings={() => leaveWizard(() => navigate("/admin/platform?tab=access", { replace: true }))}
      >
        {overviewError && (
          <div className="mb-4">
            <MessageLine kind="error" message={overviewError} />
          </div>
        )}

        <StepPanel active={activeStep === "auth"}>
          <SetupAuthCard state={state} onUpdated={onStateUpdated} onDirty={reportDirty} />
        </StepPanel>

        <StepPanel active={activeStep === "access"}>
          <SetupAccessForm
            overview={overview}
            state={state}
            onGoToAuth={() => goTo(FULL_STEPS.findIndex((step) => step.id === "auth"))}
            onDirty={reportDirty}
          />
        </StepPanel>

        <StepPanel active={activeStep === "storage"}>
          <SetupStorageForm overview={overview} onDirty={reportDirty} />
        </StepPanel>

        <StepPanel active={activeStep === "mode"}>
          <SetupModeForm onDirty={reportDirty} />
        </StepPanel>

        <StepPanel active={activeStep === "mail"}>
          <SetupMailForm
            skipped={mailSkipped}
            onSkipChange={setMailSkipped}
            onSaved={() => void onStateUpdated()}
            onDirty={reportDirty}
          />
        </StepPanel>
      </SetupShell>
      <UnappliedChangesDialog pending={pending} onStay={stay} />
    </>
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
