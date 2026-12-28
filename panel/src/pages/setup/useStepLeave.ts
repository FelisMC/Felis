import { useCallback, useState } from "react";
import { useUnsavedGuard } from "@/lib/hooks";
import type { WizardStepId } from "./setupWizard.utils";

export type ReportDirty = (step: WizardStepId, dirty: boolean) => void;

export interface PendingLeave {
  steps: WizardStepId[];
  leavesWizard: boolean;
  go: () => void;
}

/** useStepLeave asks before the wizard moves past steps whose edits have not been applied. */
export function useStepLeave(active: WizardStepId) {
  const [dirtySteps, setDirtySteps] = useState<WizardStepId[]>([]);
  const [pending, setPending] = useState<PendingLeave | null>(null);
  const activeDirty = dirtySteps.includes(active);
  useUnsavedGuard(dirtySteps.length > 0);

  const reportDirty = useCallback<ReportDirty>((step, dirty) => {
    setDirtySteps((current) => {
      if (current.includes(step) === dirty) return current;
      return dirty ? [...current, step] : current.filter((id) => id !== step);
    });
  }, []);

  function leaveStep(go: () => void) {
    if (activeDirty) setPending({ steps: [active], leavesWizard: false, go });
    else go();
  }

  function leaveWizard(go: () => void) {
    if (dirtySteps.length > 0) setPending({ steps: dirtySteps, leavesWizard: true, go });
    else go();
  }

  return { reportDirty, activeDirty, leaveStep, leaveWizard, pending, stay: () => setPending(null) };
}
