import { useEffect, useRef, useState, type ReactNode } from "react";
import { Download, ExternalLink, Loader2, RefreshCw, type LucideIcon } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { MessageLine } from "@/components/MessageLine";
import { api, humanizeError, isNotFound } from "@/lib/api";
import { isJobSucceeded, JobStatus } from "@/lib/domain";
import { saveBlob } from "@/lib/download";
import { useAsync, usePolling, useRefreshSignal } from "@/lib/hooks";
import type { HostTaskAction, NodeControlRequest, NodeControlTask } from "@/lib/types";
import { cloudflareLogin, hostTaskLabels, supportsFrom, taskBadgeVariant } from "@/components/hostTask.utils";

/** useHostTask starts and follows the host task of one card; onSucceeded runs once when a followed task succeeds, and matches leaves out tasks of other cards. */
export function useHostTask(
  actions: HostTaskAction[],
  onSucceeded?: () => void,
  matches: (request: NodeControlRequest) => boolean = () => true,
) {
  const list = useAsync(api.nodeTasks, [], { coalesce: true });
  const [chosen, setChosen] = useState<string | null>(null);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const awaited = useRef<string | null>(null);
  const supports = supportsFrom(list.data?.actions);
  const unsupported = actions.some((a) => !supports(a));
  const latest = list.data?.tasks.find((t) => (actions as string[]).includes(t.request.action) && matches(t.request));
  const own = list.data?.tasks.find((t) => t.id === chosen);
  const superseded = !!latest && !!own && Date.parse(latest.startedAt) > Date.parse(own.startedAt);
  const id = superseded ? latest.id : (chosen ?? latest?.id ?? null);
  const detail = useAsync(() => (id ? api.nodeTask(id) : Promise.resolve(null)), [id], { coalesce: true });
  const gone = isNotFound(detail.error);
  const task = gone ? null : detail.data;
  const running = task?.state === JobStatus.Running;
  const pending = !!chosen && !task && !gone;
  const otherRunning = !!list.data?.tasks.some((t) => t.state === JobStatus.Running && t.id !== id);
  let pollIntervalMs = 30000;
  if (running || pending) {
    pollIntervalMs = 2000;
  } else if (otherRunning) {
    pollIntervalMs = 5000;
  }
  usePolling(() => {
    list.reload();
    if (id && !gone) detail.reload();
  }, pollIntervalMs);
  useRefreshSignal(list.reload);
  useRefreshSignal(detail.reload);
  // A task started elsewhere may have ended before it is first listed here.
  const listed = useRef<string | null | undefined>(undefined);
  useEffect(() => {
    if (!list.data) return;
    const before = listed.current;
    listed.current = latest?.id ?? null;
    if (before === undefined || !latest || latest.id === before || latest.id === chosen) return;
    awaited.current = latest.id;
  }, [list.data, latest, chosen]);
  useEffect(() => {
    if (!task) return;
    if (task.state === JobStatus.Running) awaited.current = task.id;
    if (awaited.current !== task.id || !isJobSucceeded(task.state)) return;
    awaited.current = null;
    onSucceeded?.();
  }, [task, onSucceeded]);
  async function start(request: NodeControlRequest): Promise<NodeControlTask | null> {
    setStarting(true);
    setError(null);
    try {
      const created = await api.startNodeTask(request);
      awaited.current = created.id;
      setChosen(created.id);
      list.reload();
      return created;
    } catch (e) {
      setError(humanizeError(e));
      return null;
    } finally {
      setStarting(false);
    }
  }
  return {
    available: list.data?.available === true && !unsupported,
    unsupported,
    /** No list has been read yet; a failed read is repeated. */
    loading: !list.data,
    listError: list.error,
    detailError: detail.error,
    task,
    /** The task this card started, once its detail has been read. */
    started: task?.id === chosen ? task : null,
    running,
    otherRunning,
    busy: starting || pending || running || otherRunning,
    starting,
    error,
    start,
    supports,
  };
}

export function HostTaskStatus({ task, onRetry, retryDisabled }: { task: NodeControlTask; onRetry?: () => void; retryDisabled?: boolean }) {
  const { t } = useTranslation("admin");
  const [downloading, setDownloading] = useState(false);
  const [downloadError, setDownloadError] = useState<string | null>(null);
  const login = task.state === JobStatus.Running ? cloudflareLogin.exec(task.log ?? "")?.[0] : undefined;
  const labels = hostTaskLabels(t, task);
  async function download() {
    setDownloading(true);
    setDownloadError(null);
    try {
      const file = await api.nodeTaskArtifact(task.id);
      saveBlob(file.blob, file.filename);
    } catch (e) {
      setDownloadError(humanizeError(e));
    } finally {
      setDownloading(false);
    }
  }
  return (
    <section aria-label={t("host_task_progress")} className="space-y-3 rounded-lg border border-border p-4">
      <div className="flex flex-wrap items-center gap-3">
        <Badge variant={taskBadgeVariant(task.state)}>
          {task.state === JobStatus.Running && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
          {t(`node_control_state_${task.state}`)}
        </Badge>
        <span className="text-sm font-medium">{labels.action}</span>
        <span className="text-sm text-muted-foreground">{labels.stage}</span>
      </div>
      <p className="text-xs text-muted-foreground">
        {t("node_control_started", { time: new Date(task.startedAt).toLocaleString() })}
        {task.finishedAt && ` · ${t("host_task_finished", { time: new Date(task.finishedAt).toLocaleString() })}`}
      </p>
      {login && (
        <div className="space-y-2 rounded-md border border-primary/30 bg-primary/5 p-3">
          <p className="text-sm">{t("host_cloudflare_login")}</p>
          <Button asChild size="sm">
            <a href={login} target="_blank" rel="noopener noreferrer"><ExternalLink />{t("host_cloudflare_login_open")}</a>
          </Button>
        </div>
      )}
      {task.error && <MessageLine kind="error" message={task.error} />}
      {isJobSucceeded(task.state) && task.artifact && (
        <div className="flex flex-wrap items-center gap-3">
          <Button variant="outline" size="sm" disabled={downloading} onClick={() => void download()}>
            {downloading ? <Loader2 className="animate-spin" /> : <Download />}
            {t("host_task_download")}
          </Button>
          <span className="text-xs text-muted-foreground break-all">{task.artifact.split("/").pop()}</span>
        </div>
      )}
      {downloadError && <MessageLine kind="error" message={downloadError} />}
      <details open={task.state !== "succeeded" || task.request.action === "domain-check"} className="group">
        <summary className="cursor-pointer text-xs font-medium text-muted-foreground">{t("node_control_log")}</summary>
        <pre aria-label={t("node_control_log")} className="mt-2 max-h-72 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap break-all">
          {task.log || t("node_control_log_pending")}
        </pre>
      </details>
      {task.state === "failed" && onRetry && (
        <Button variant="outline" size="sm" disabled={retryDisabled} onClick={onRetry}><RefreshCw />{t("node_control_retry")}</Button>
      )}
    </section>
  );
}

/** useHostSupport answers whether this install runs a host action, counting it as runnable until the list arrives. */
export function useHostSupport() {
  const list = useAsync(api.nodeTasks, [], { coalesce: true });
  return supportsFrom(list.data?.actions);
}

/** HostTaskNotice is the line a card shows while the host runs another task. */
export function HostTaskNotice({ otherRunning, available, loading, listError }: {
  otherRunning: boolean;
  available: boolean;
  loading: boolean;
  /** Why the task list could not be read. */
  listError?: unknown;
}) {
  const { t } = useTranslation("admin");
  if (loading && listError) return <MessageLine kind="error" message={humanizeError(listError)} />;
  if (loading) {
    return (
      <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" />
        {t("node_control_loading")}
      </p>
    );
  }
  if (!available) return <p role="status" className="text-sm text-muted-foreground">{t("node_control_unavailable")}</p>;
  if (otherRunning) return <p role="status" className="text-sm text-muted-foreground">{t("host_task_other_running")}</p>;
  return null;
}

type HostTaskState = Pick<ReturnType<typeof useHostTask>, "otherRunning" | "available" | "loading" | "listError" | "error" | "task">;

/** HostTaskCard is the shell of a card that runs a host task. */
export function HostTaskCard({ icon: Icon, title, badge, description, host, children }: {
  icon: LucideIcon;
  title: string;
  badge?: ReactNode;
  description: string;
  host: HostTaskState;
  children?: ReactNode;
}) {
  return (
    <Card>
      <CardHeader className="flex-row flex-wrap items-center gap-3">
        <CardTitle className="flex items-center gap-2">
          <Icon className="h-4 w-4 text-primary" aria-hidden="true" />
          {title}
        </CardTitle>
        {badge}
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">{description}</p>
        <HostTaskNotice otherRunning={host.otherRunning} available={host.available} loading={host.loading} listError={host.listError} />
        {children}
        {host.error && <MessageLine kind="error" message={host.error} />}
        {host.task && <HostTaskStatus task={host.task} />}
      </CardContent>
    </Card>
  );
}
