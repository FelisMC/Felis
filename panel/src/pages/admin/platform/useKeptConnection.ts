import { useLocation } from "react-router";
import { isJobFailed } from "@/lib/domain";
import { useStable } from "@/lib/hooks";
import type { NodeControlTask } from "@/lib/types";

/** useKeptConnection returns the inputs of the failed access change that the hand-off page came back from, while it is still the latest task. */
export function useKeptConnection(task: NodeControlTask | null): Record<string, string> | undefined {
  const { state } = useLocation() as { state: { failedTask?: string } | null };
  const returned = task !== null && task.id === state?.failedTask && isJobFailed(task.state);
  return useStable(returned && task.request.action === "connection-configure" ? task.request.params : undefined);
}
