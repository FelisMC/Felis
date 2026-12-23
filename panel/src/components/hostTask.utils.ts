import type { TFunction } from "i18next";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";
import type { HostTaskAction, NodeControlRequest, NodeControlTask } from "@/lib/types";

export function taskBadgeVariant(state: string): "destructive" | "default" | "muted" {
  if (isJobFailed(state)) return "destructive";
  if (isJobSucceeded(state)) return "default";
  return "muted";
}

/** hostTaskLabels names a task's action and stage, falling back to the node-control copy. */
export function hostTaskLabels(t: TFunction, task: NodeControlTask) {
  const { action } = task.request;
  return {
    action: t(`admin:host_action_${action}`, { defaultValue: t(`admin:node_control_${action}`, { defaultValue: action }) }),
    stage: t(`admin:host_stage_${task.stage}`, {
      defaultValue: t(`admin:node_control_stage_${task.stage}`, { defaultValue: task.stage }),
    }),
  };
}

// An install that lists no actions runs every one.
export function supportsFrom(offered: NodeControlRequest["action"][] | undefined) {
  return (action: HostTaskAction) => !offered || offered.includes(action);
}

export const cloudflareLogin = /https:\/\/dash\.cloudflare\.com\/argotunnel\S+/;
