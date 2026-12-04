import { useEffect, useState } from "react";
import { Loader2, Play, RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { MessageLine } from "@/components/MessageLine";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { api, humanizeError } from "@/lib/api";
import { isJobFailed, isJobSucceeded, JobStatus } from "@/lib/domain";
import { useAsync, usePolling, useRefreshSignal } from "@/lib/hooks";
import type { NodeControlRequest, NodeControlTask } from "@/lib/types";

// Each operation states its own maintenance impact; joining and approving workers share one.
const nodeActions = ["enable", "join", "approve", "upgrade", "fence", "unfence", "enable-ha", "join-controller"] as const;

const confirmKeys: Partial<Record<NodeControlRequest["action"], string>> = {
  enable: "node_control_confirm_enable",
  upgrade: "node_control_confirm_upgrade",
  "enable-ha": "node_control_confirm_enable_ha",
  "join-controller": "node_control_confirm_join_controller",
};

const ipHintKeys: Partial<Record<NodeControlRequest["action"], string>> = {
  enable: "node_control_enable_ip_hint",
  "join-controller": "node_control_controller_ip_hint",
};

const submitLabelKeys: Partial<Record<NodeControlRequest["action"], string>> = {
  enable: "node_control_enable",
  "enable-ha": "node_control_enable-ha",
};

function taskBadgeVariant(state: string): "destructive" | "default" | "muted" {
  if (isJobFailed(state)) return "destructive";
  if (isJobSucceeded(state)) return "default";
  return "muted";
}

function taskDisplayState(state: string, hasError: boolean): string {
  if (state === JobStatus.Running && hasError) return "unknown";
  return state;
}

export function NodeControlPanel({
  distributed,
  controllerHA = false,
  preset = null,
}: {
  distributed: boolean | null;
  controllerHA?: boolean;
  preset?: { action: NodeControlRequest["action"]; name?: string; seq: number } | null;
}) {
  const { t, i18n } = useTranslation("admin");
  const runbook = `https://docs.felismc.com${i18n.language.startsWith("zh") ? "" : "/en"}/guide/distributed`;
  const reauth = useReauth();
  const tasks = useAsync(api.nodeTasks, [], { coalesce: true });
  const [id, setId] = useState<string | null>(null);
  const [action, setAction] = useState<NodeControlRequest["action"]>(distributed ? "join" : "enable");
  const [name, setName] = useState("");
  const [ssh, setSSH] = useState("");
  const [ip, setIP] = useState("");
  const [peers, setPeers] = useState("");
  const [vip, setVip] = useState("");
  const [vipInterface, setVipInterface] = useState("");
  const [vrid, setVrid] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const [enabling, setEnabling] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const presetSeq = preset?.seq;
  const presetAction = preset?.action;
  const presetName = preset?.name;
  useEffect(() => {
    if (presetSeq === undefined || !presetAction) return;
    if (presetAction === "enable") setEnabling(true);
    setAction(presetAction);
    setName(presetName ?? "");
    setConfirmed(false);
    setError(null);
  }, [presetSeq, presetAction, presetName]);

  const progress = useAsync(() => (id ? api.nodeTask(id) : Promise.resolve(null)), [id], { coalesce: true });
  const task = progress.data;
  const running = tasks.data?.tasks.some((entry) => entry.state === JobStatus.Running) || task?.state === JobStatus.Running;
  const busy = submitting || !!running;
  const available = tasks.data?.available === true && !tasks.error && distributed !== null;

  useEffect(() => {
    if (distributed === null) return;
    setAction(distributed ? "join" : "enable");
    setConfirmed(false);
  }, [distributed, controllerHA]);

  const nodeTasks = tasks.data?.tasks.filter((entry) => (nodeActions as readonly string[]).includes(entry.request.action)) ?? [];
  const firstNodeTask = nodeTasks[0]?.id;
  useEffect(() => {
    if (!id && firstNodeTask) setId(firstNodeTask);
  }, [id, firstNodeTask]);

  usePolling(
    () => {
      tasks.reload();
      if (id) progress.reload();
    },
    running || progress.error || tasks.error ? 3000 : 10000,
  );
  useRefreshSignal(tasks.reload);
  useRefreshSignal(progress.reload);

  const needsNode = action !== "enable" && action !== "enable-ha";
  const needsIP = action === "enable" || action === "join" || action === "join-controller";
  const ha = action === "enable-ha" || action === "join-controller";
  const confirmKey = confirmKeys[action] ?? "node_control_confirm_worker";
  const ipHint = ipHintKeys[action] ?? "node_control_ip_hint";
  const submitKey = submitLabelKeys[action] ?? "node_control_submit";

  async function run(retry = false) {
    if (!available || busy || (!retry && !confirmed)) return;
    setSubmitting(true);
    setError(null);
    try {
      const params: Record<string, string> = {};
      if (action === "enable-ha" && vip.trim()) {
        params.vip = vip.trim();
        if (vipInterface.trim()) params.vipInterface = vipInterface.trim();
        if (vrid.trim()) params.vrid = vrid.trim();
      }
      const startPayload: Parameters<typeof api.startNodeTask>[0] = {
        action,
        confirmMaintenance: confirmed,
      };
      if (needsNode) {
        startPayload.name = name.trim();
        startPayload.sshTarget = ssh.trim();
      }
      if (needsIP) {
        startPayload.externalIP = ip.trim();
        startPayload.peers = peers.split(/[\s,]+/).filter(Boolean);
      }
      if (Object.keys(params).length > 0) {
        startPayload.params = params;
      }
      const result: NodeControlTask = await reauth.guard(() =>
        retry && id ? api.retryNodeTask(id) : api.startNodeTask(startPayload),
      );
      setId(result.id);
      setConfirmed(false);
      tasks.reload();
    } catch (e) {
      if (!isReauthCancelled(e)) setError(humanizeError(e));
    } finally {
      setSubmitting(false);
    }
  }

  const showForm = distributed === true || (distributed === false && enabling);
  const valid = confirmed && (!needsNode || (!!name.trim() && !!ssh.trim())) && (!needsIP || !!ip.trim());
  const hasPollError = Boolean(progress.error || tasks.error);

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("node_control_title")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">{t("node_control_description")}</p>
        {tasks.loading && !tasks.data && (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("node_control_loading")}
          </p>
        )}
        {tasks.error != null && <MessageLine kind="error" message={humanizeError(tasks.error)} />}
        {tasks.data?.available === false && (
          <p role="status" className="text-sm text-muted-foreground">{t("node_control_unavailable")}</p>
        )}
        {running && task?.state !== JobStatus.Running && (
          <div className="flex flex-wrap items-center gap-3">
            <p role="status" className="text-sm text-muted-foreground">{t("node_control_other_running")}</p>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                const active = tasks.data?.tasks.find((entry) => entry.state === JobStatus.Running);
                if (active) setId(active.id);
              }}
            >
              {t("node_control_show_running")}
            </Button>
          </div>
        )}
        {distributed === null && (
          <p role="status" className="text-sm text-muted-foreground">{t("node_control_mode_loading")}</p>
        )}
        {distributed === false && !enabling && (
          <div className="space-y-3 rounded-lg border border-border p-4">
            <p className="text-sm leading-relaxed">{t("node_control_enable_required")}</p>
            <Button
              disabled={!available || busy}
              onClick={() => {
                setEnabling(true);
                setConfirmed(false);
              }}
            >
              {t("node_control_enable")}
            </Button>
          </div>
        )}
        {showForm && (
          <>
            <div className="grid gap-5 md:grid-cols-2">
              {distributed === true && (
                <div className="space-y-2">
                  <Label htmlFor="node-action">{t("node_control_action")}</Label>
                  <Select
                    value={action}
                    disabled={!available || busy}
                    onValueChange={(value) => {
                      setAction(value as NodeControlRequest["action"]);
                      setConfirmed(false);
                    }}
                  >
                    <SelectTrigger id="node-action">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="join">{t("node_control_join")}</SelectItem>
                      <SelectItem value="approve">{t("node_control_approve")}</SelectItem>
                      <SelectItem value="upgrade">{t("node_control_upgrade")}</SelectItem>
                      {controllerHA ? (
                        <SelectItem value="join-controller">{t("node_control_join-controller")}</SelectItem>
                      ) : (
                        <SelectItem value="enable-ha">{t("node_control_enable-ha")}</SelectItem>
                      )}
                    </SelectContent>
                  </Select>
                </div>
              )}
              {needsNode && (
                <>
                  <div className="space-y-2">
                    <Label htmlFor="node-name">{t("node_control_name")}</Label>
                    <Input
                      id="node-name"
                      value={name}
                      disabled={!available || busy}
                      onChange={(e) => setName(e.target.value)}
                      placeholder={action === "join-controller" ? "controller-02" : "worker-01"}
                    />
                  </div>
                  <div className="space-y-2">
                    <Label htmlFor="node-ssh">{t("node_control_ssh")}</Label>
                    <Input
                      id="node-ssh"
                      value={ssh}
                      disabled={!available || busy}
                      onChange={(e) => setSSH(e.target.value)}
                      placeholder="root@192.168.1.20"
                    />
                    <p className="text-xs text-muted-foreground">{t("node_control_ssh_hint")}</p>
                  </div>
                </>
              )}
              {needsIP && (
                <>
                  <div className="space-y-2">
                    <Label htmlFor="node-ip">{t("node_control_ip")}</Label>
                    <Input
                      id="node-ip"
                      value={ip}
                      disabled={!available || busy}
                      onChange={(e) => setIP(e.target.value)}
                      placeholder="192.168.1.20"
                    />
                    <p className="text-xs text-muted-foreground">{t(ipHint)}</p>
                  </div>
                  <div className="space-y-2 md:col-span-2">
                    <Label htmlFor="node-peers">{t("node_control_peers")}</Label>
                    <Input
                      id="node-peers"
                      value={peers}
                      disabled={!available || busy}
                      onChange={(e) => setPeers(e.target.value)}
                      placeholder="192.168.1.21/32, 192.168.1.22/32"
                    />
                    <p className="text-xs text-muted-foreground">{t("node_control_peers_hint")}</p>
                  </div>
                </>
              )}
            </div>
            {action === "enable-ha" && (
              <div className="grid gap-5 md:grid-cols-3">
                <div className="space-y-2">
                  <Label htmlFor="node-vip">{t("node_control_vip")}</Label>
                  <Input
                    id="node-vip"
                    value={vip}
                    disabled={!available || busy}
                    onChange={(e) => setVip(e.target.value)}
                    placeholder="192.168.1.50"
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="node-vip-interface">{t("node_control_vip_interface")}</Label>
                  <Input
                    id="node-vip-interface"
                    value={vipInterface}
                    disabled={!available || busy || !vip.trim()}
                    onChange={(e) => setVipInterface(e.target.value)}
                    placeholder="eth0"
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="node-vrid">{t("node_control_vrid")}</Label>
                  <Input
                    id="node-vrid"
                    type="number"
                    min={1}
                    max={255}
                    value={vrid}
                    disabled={!available || busy || !vip.trim()}
                    onChange={(e) => setVrid(e.target.value)}
                    placeholder="51"
                  />
                </div>
                <p className="text-xs leading-relaxed text-muted-foreground md:col-span-3">
                  {t("node_control_vip_hint")}
                </p>
              </div>
            )}
            {ha && <p className="text-sm leading-relaxed text-muted-foreground">{t("node_control_ha_hint")}</p>}
            <div className="flex items-start gap-3 rounded-lg border border-border p-4">
              <Switch id="node-confirm" checked={confirmed} disabled={!available || busy} onCheckedChange={setConfirmed} />
              <Label htmlFor="node-confirm" className="text-sm leading-relaxed">{t(confirmKey)}</Label>
            </div>
            {error && <MessageLine kind="error" message={error} />}
            {available && !busy && !valid && (
              <p className="text-sm text-muted-foreground">{t("node_control_incomplete")}</p>
            )}
            <div className="flex flex-wrap gap-3">
              <Button disabled={!available || busy || !valid} onClick={() => void run()}>
                {submitting ? <Loader2 className="animate-spin" /> : <Play />}
                {t(submitKey)}
              </Button>
              {distributed === false && (
                <Button
                  variant="outline"
                  disabled={busy}
                  onClick={() => {
                    setEnabling(false);
                    setConfirmed(false);
                  }}
                >
                  {t("node_control_back")}
                </Button>
              )}
            </div>
          </>
        )}
        <details className="rounded-lg border border-border p-4">
          <summary className="cursor-pointer text-sm font-medium">{t("node_control_prerequisites")}</summary>
          <p className="mt-3 text-sm leading-relaxed text-muted-foreground">{t("node_control_prerequisites_body")}</p>
          <Button asChild variant="outline" size="sm" className="mt-3">
            <a href={runbook} target="_blank" rel="noopener noreferrer">{t("platform_distribution_runbook")}</a>
          </Button>
        </details>
        {!!nodeTasks.length && (
          <div className="space-y-2">
            <Label htmlFor="node-task">{t("node_control_history")}</Label>
            <Select value={id ?? undefined} onValueChange={setId}>
              <SelectTrigger id="node-task">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {nodeTasks.map((entry) => (
                  <SelectItem key={entry.id} value={entry.id}>
                    {t(`node_control_${entry.request.action}`)} · {entry.request.name || t("node_control_controller")} ·{" "}
                    {new Date(entry.startedAt).toLocaleString()} · {t(`node_control_state_${entry.state}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        )}
        {progress.error != null && (
          <MessageLine kind="error" message={t("node_control_connection_lost", { error: humanizeError(progress.error) })} />
        )}
        {id && progress.loading && !task && (
          <p role="status" className="text-sm text-muted-foreground">{t("node_control_loading")}</p>
        )}
        {task && (
          <section aria-label={t("node_control_progress")} className="space-y-3 rounded-lg border border-border p-4">
            <div className="flex flex-wrap items-center gap-3">
              <Badge variant={taskBadgeVariant(task.state)}>
                {t(`node_control_state_${taskDisplayState(task.state, hasPollError)}`)}
              </Badge>
              <span className="text-sm">{t(`node_control_stage_${task.stage}`, { defaultValue: task.stage })}</span>
            </div>
            <p className="text-xs text-muted-foreground">
              {t("node_control_task_id")}: <code>{task.id}</code>
            </p>
            <p className="text-xs text-muted-foreground">
              {t("node_control_started", { time: new Date(task.startedAt).toLocaleString() })} · {t("node_control_timeout")}
            </p>
            {task.error && <MessageLine kind="error" message={task.error} />}
            <pre
              aria-label={t("node_control_log")}
              className="max-h-80 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap break-all"
            >
              {task.log || t("node_control_log_pending")}
            </pre>
            {isJobFailed(task.state) && (
              <>
                <p className="text-sm text-muted-foreground">{t("node_control_retry_hint")}</p>
                <Button variant="outline" disabled={!available || busy} onClick={() => void run(true)}>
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
      </CardContent>
      {reauth.dialog}
    </Card>
  );
}
