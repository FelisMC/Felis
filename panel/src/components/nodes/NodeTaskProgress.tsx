import { RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { taskBadge, taskErrorText, taskLogText } from "@/components/hostTask.utils";
import { MessageLine } from "@/components/MessageLine";
import { humanizeError, isNotFound } from "@/lib/api";
import { isJobFailed, isJobSucceeded, JobStatus } from "@/lib/domain";
import type { NodeControlTask } from "@/lib/types";

interface NodeTaskProgressProps {
  id: string | null;
  nodeTasks: NodeControlTask[];
  task: NodeControlTask | null | undefined;
  progressLoading: boolean;
  progressError: unknown;
  hasPollError: boolean;
  available: boolean;
  busy: boolean;
  onSelectId: (id: string) => void;
  onRetry: (id: string) => void;
}

export function NodeTaskProgress({
  id,
  nodeTasks,
  task,
  progressLoading,
  progressError,
  hasPollError,
  available,
  busy,
  onSelectId,
  onRetry,
}: NodeTaskProgressProps) {
  const { t } = useTranslation("admin");
  const gone = isNotFound(progressError);

  return (
    <>
      {!!nodeTasks.length && (
        <div className="space-y-2">
          <Label htmlFor="node-task">{t("node_control_history")}</Label>
          <Select value={id ?? ""} onValueChange={onSelectId}>
            <SelectTrigger id="node-task">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {nodeTasks.map((entry) => (
                <SelectItem key={entry.id} value={entry.id}>
                  {t(`node_control_${entry.request.action}`)} · {entry.request.name || t("node_control_controller")} ·{" "}
                  {new Date(entry.startedAt).toLocaleString()} · {taskBadge(t, entry).label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
      )}
      {gone && <MessageLine kind="error" message={t("node_control_gone")} />}
      {progressError != null && !gone && (
        <MessageLine kind="error" message={t("node_control_connection_lost", { error: humanizeError(progressError) })} />
      )}
      {id && progressLoading && !task && !gone && (
        <p role="status" className="text-sm text-muted-foreground">{t("node_control_loading")}</p>
      )}
      {task && !gone && (
        <section aria-label={t("node_control_progress")} className="space-y-3 rounded-lg border border-border p-4">
          <div className="flex flex-wrap items-center gap-3">
            <Badge variant={taskBadge(t, task).variant}>
              {task.state === JobStatus.Running && hasPollError ? t("node_control_state_unknown") : taskBadge(t, task).label}
            </Badge>
            <span className="text-sm">{t(`node_control_stage_${task.stage}`, { defaultValue: task.stage })}</span>
          </div>
          <p className="text-xs text-muted-foreground">
            {t("node_control_task_id")}: <code>{task.id}</code>
          </p>
          <p className="text-xs text-muted-foreground">
            {t("node_control_started", { time: new Date(task.startedAt).toLocaleString() })} · {t("node_control_timeout")}
          </p>
          {task.error && <MessageLine kind="error" message={taskErrorText(t, task) ?? task.error} />}
          <pre
            aria-label={t("node_control_log")}
            className="max-h-80 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap break-all"
          >
            {taskLogText(t, task) || t("node_control_log_pending")}
          </pre>
          {isJobFailed(task.state) && (
            <>
              <p className="text-sm text-muted-foreground">
                {t(task.request.action === "approve" ? "node_control_retry_hint_approve" : "node_control_retry_hint")}
              </p>
              <Button variant="outline" disabled={!available || busy} onClick={() => onRetry(task.id)}>
                <RefreshCw />
                {t("node_control_retry")}
              </Button>
            </>
          )}
          {isJobSucceeded(task.state) && (task.request.action === "enable" || task.request.action === "enable-ha") && (
            <Button variant="outline" onClick={() => window.location.reload()}>
              {t("node_control_refresh_deployment")}
            </Button>
          )}
        </section>
      )}
    </>
  );
}
