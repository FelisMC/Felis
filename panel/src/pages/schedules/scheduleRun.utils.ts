import type { TFunction } from "i18next";
import type { Schedule, ScheduleRunState } from "@/lib/types";

// A run in one of these states only waits, so felis-api lets the task be switched off or deleted.
const WAITING = new Set<ScheduleRunState>(["queued", "delaying", "restart_notice"]);

/** During a run a task can only be switched off, which ends the run. */
export const canSwitch = (s: Schedule) => !s.run_state || (s.enabled && WAITING.has(s.run_state));
export const canDelete = (s: Schedule) => !s.run_state || (!s.run_resume && WAITING.has(s.run_state));

// progress is what a run in progress is doing: "Step 2 of 3: Waiting for the server to stop…".
export function progress(s: Schedule, t: TFunction): string {
  const state = t(`run_state_${s.run_state}`);
  return s.steps.length > 1 ? t("run_progress", { step: s.run_step + 1, total: s.steps.length, state }) : state;
}
