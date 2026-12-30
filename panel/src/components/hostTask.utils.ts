import type { TFunction } from "i18next";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";
import type { HostTaskAction, NodeControlRequest, NodeControlTask } from "@/lib/types";

function taskBadgeVariant(state: string): "destructive" | "default" | "muted" {
  if (isJobFailed(state)) return "destructive";
  if (isJobSucceeded(state)) return "default";
  return "muted";
}

/** taskBadge names a task's state; a failure that kept its change or left the result unconfirmed has its own label. */
export function taskBadge(t: TFunction, task: NodeControlTask) {
  if (!task.outcome) return { variant: taskBadgeVariant(task.state), label: t(`admin:node_control_state_${task.state}`) };
  return { variant: "warning" as const, label: t(`admin:host_outcome_${task.outcome}`) };
}

/** taskErrorText explains a failed task, or gives the host's own words when the panel has no text for the cause. */
export function taskErrorText(t: TFunction, task: NodeControlTask): string | undefined {
  if (task.outcome) return t(`admin:host_outcome_${task.outcome}_hint`);
  if (task.errorCode) return t(`admin:host_error_${task.errorCode}`, { defaultValue: task.error ?? task.errorCode });
  return task.error;
}

/** taskLogText is the log, followed by the host's own error where the page shows an explanation instead. */
export function taskLogText(t: TFunction, task: NodeControlTask): string {
  const original = taskErrorText(t, task) === task.error ? undefined : task.error;
  return [task.log?.trimEnd(), original].filter(Boolean).join("\n\n");
}

function hostStageLabel(t: TFunction, task: NodeControlTask): string {
  const stage = t(`admin:host_stage_${task.stage}`, {
    defaultValue: t(`admin:node_control_stage_${task.stage}`, { defaultValue: task.stage }),
  });
  if (!isJobSucceeded(task.state)) return stage;
  return t(`admin:host_done_${task.request.action}`, { defaultValue: stage });
}

/** hostActionLabel names a host action, falling back to the node-control copy. */
export function hostActionLabel(t: TFunction, action: string): string {
  return t(`admin:host_action_${action}`, { defaultValue: t(`admin:node_control_${action}`, { defaultValue: action }) });
}

/** hostTaskLabels names a task's action and stage. */
export function hostTaskLabels(t: TFunction, task: NodeControlTask) {
  return { action: hostActionLabel(t, task.request.action), stage: hostStageLabel(t, task) };
}

// An install that lists no actions runs every one.
export function supportsFrom(offered: NodeControlRequest["action"][] | undefined) {
  return (action: HostTaskAction) => !offered || offered.includes(action);
}

export const cloudflareLogin = /https:\/\/dash\.cloudflare\.com\/argotunnel\S+/;
