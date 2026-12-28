import { useEffect, useRef, useState } from "react";
import { Loader2, Play } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { MessageLine } from "@/components/MessageLine";
import { api, humanizeError, isNotFound } from "@/lib/api";
import { JobStatus } from "@/lib/domain";
import { useAsync, usePolling, useRefreshSignal } from "@/lib/hooks";
import { NODE_ACTIONS } from "@/lib/nodes";
import type { NodeControlRequest, NodeControlTask } from "@/lib/types";
import { CLUSTER_UPGRADE_ID, ClusterJoinSteps } from "./nodes/ClusterJoinSteps";
import { NodeControlFields } from "./nodes/NodeControlFields";
import { NodeTaskProgress } from "./nodes/NodeTaskProgress";

const CONFIRM_ID = "node-confirm";

// Each operation states its own maintenance impact; joining and approving workers share one.
const confirmKeys: Partial<Record<NodeControlRequest["action"], string>> = {
  enable: "node_control_confirm_enable",
  upgrade: "node_control_confirm_upgrade",
  "enable-ha": "node_control_confirm_enable_ha",
  "join-controller": "node_control_confirm_join_controller",
};

const submitLabelKeys: Partial<Record<NodeControlRequest["action"], string>> = {
  enable: "node_control_enable",
  "enable-ha": "node_control_enable-ha",
};

function defaultNodeAction(inCluster: boolean, distributed: boolean): NodeControlRequest["action"] {
  if (inCluster) return "approve";
  if (distributed) return "join";
  return "enable";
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

  // Inside the cluster the panel only approves nodes; joining or updating one runs on the hosts.
  const inCluster = tasks.data?.actions !== undefined;
  const presetSeq = preset?.seq;
  const presetAction = preset?.action;
  const presetName = preset?.name;
  const joinSteps = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (presetSeq === undefined || !presetAction) return;
    if (inCluster && presetAction !== "approve") {
      const target = presetAction === "upgrade" ? document.getElementById(CLUSTER_UPGRADE_ID) : joinSteps.current;
      target?.scrollIntoView({ behavior: "smooth", block: "start" });
      joinSteps.current?.focus({ preventScroll: true });
      return;
    }
    if (presetAction === "enable") setEnabling(true);
    setAction(presetAction);
    setName(presetName ?? "");
    setConfirmed(false);
    setError(null);
    if (!inCluster) return;
    const confirm = document.getElementById(CONFIRM_ID);
    confirm?.scrollIntoView({ behavior: "smooth", block: "center" });
    confirm?.focus({ preventScroll: true });
  }, [presetSeq, presetAction, presetName, inCluster]);

  const progress = useAsync(() => (id ? api.nodeTask(id) : Promise.resolve(null)), [id], { coalesce: true });
  const gone = isNotFound(progress.error);
  const task = gone ? null : progress.data;
  const running =
    tasks.data?.tasks.some((entry) => entry.state === JobStatus.Running) || task?.state === JobStatus.Running;
  const busy = submitting || !!running;
  const available = tasks.data?.available === true && !tasks.error && distributed !== null;

  useEffect(() => {
    if (distributed === null) return;
    setAction(defaultNodeAction(inCluster, distributed));
    setConfirmed(false);
  }, [distributed, controllerHA, inCluster]);

  const nodeTasks =
    tasks.data?.tasks.filter((entry) => (NODE_ACTIONS as readonly string[]).includes(entry.request.action)) ?? [];
  const firstNodeTask = nodeTasks[0]?.id;
  useEffect(() => {
    if (!id && firstNodeTask) setId(firstNodeTask);
  }, [id, firstNodeTask]);

  usePolling(
    () => {
      tasks.reload();
      if (id && !gone) progress.reload();
    },
    running || (progress.error && !gone) || tasks.error ? 3000 : 10000,
  );
  useRefreshSignal(tasks.reload);
  useRefreshSignal(progress.reload);

  const needsNode = action !== "enable" && action !== "enable-ha";
  const needsSSH = needsNode && !inCluster;
  const needsIP = !inCluster && (action === "enable" || action === "join" || action === "join-controller");
  const ha = action === "enable-ha" || action === "join-controller";
  const confirmKey = inCluster ? "node_control_confirm_approve_cluster" : (confirmKeys[action] ?? "node_control_confirm_worker");
  const submitKey = submitLabelKeys[action] ?? "node_control_submit";

  async function submit(send: () => Promise<NodeControlTask>) {
    setSubmitting(true);
    setError(null);
    try {
      const result = await send();
      setId(result.id);
      setConfirmed(false);
      tasks.reload();
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      setSubmitting(false);
    }
  }

  function start() {
    const request: NodeControlRequest = { action, confirmMaintenance: confirmed };
    if (needsNode) request.name = name.trim();
    if (needsSSH) request.sshTarget = ssh.trim();
    if (needsIP) {
      request.externalIP = ip.trim();
      request.peers = peers.split(/[\s,]+/).filter(Boolean);
    }
    if (action === "enable-ha" && vip.trim()) {
      request.params = { vip: vip.trim() };
      if (vipInterface.trim()) request.params.vipInterface = vipInterface.trim();
      if (vrid.trim()) request.params.vrid = vrid.trim();
    }
    void submit(() => api.startNodeTask(request));
  }

  const showForm = inCluster
    ? distributed === true && action === "approve"
    : distributed === true || (distributed === false && enabling);
  const valid =
    confirmed && (!needsNode || !!name.trim()) && (!needsSSH || !!ssh.trim()) && (!needsIP || !!ip.trim());
  const hasPollError = Boolean(progress.error || tasks.error);

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("node_control_title")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">
          {t(inCluster ? "node_control_description_cluster" : "node_control_description")}
        </p>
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
        {inCluster && (
          <div ref={joinSteps} tabIndex={-1} className="rounded-lg">
            <ClusterJoinSteps runbook={runbook} />
          </div>
        )}
        {distributed === false && !enabling && !inCluster && (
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
            <NodeControlFields
              chooseAction={distributed === true && !inCluster}
              controllerHA={controllerHA}
              available={available}
              busy={busy}
              action={action}
              needsNode={needsNode}
              needsSSH={needsSSH}
              needsIP={needsIP}
              ha={ha}
              name={name}
              ssh={ssh}
              ip={ip}
              peers={peers}
              vip={vip}
              vipInterface={vipInterface}
              vrid={vrid}
              onActionChange={(value) => {
                setAction(value);
                setConfirmed(false);
              }}
              onNameChange={setName}
              onSSHChange={setSSH}
              onIPChange={setIP}
              onPeersChange={setPeers}
              onVipChange={setVip}
              onVipInterfaceChange={setVipInterface}
              onVridChange={setVrid}
            />
            <div className="flex items-start gap-3 rounded-lg border border-border p-4">
              <Switch
                id={CONFIRM_ID}
                checked={confirmed}
                disabled={!available || busy}
                onCheckedChange={setConfirmed}
              />
              <Label htmlFor={CONFIRM_ID} className="text-sm leading-relaxed">{t(confirmKey)}</Label>
            </div>
            {error && <MessageLine kind="error" message={error} />}
            {available && !busy && !valid && (
              <p className="text-sm text-muted-foreground">{t("node_control_incomplete")}</p>
            )}
            <div className="flex flex-wrap gap-3">
              <Button disabled={!available || busy || !valid} onClick={start}>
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
        {!inCluster && (
          <details className="rounded-lg border border-border p-4">
            <summary className="cursor-pointer text-sm font-medium">{t("node_control_prerequisites")}</summary>
            <p className="mt-3 text-sm leading-relaxed text-muted-foreground">{t("node_control_prerequisites_body")}</p>
            <Button asChild variant="outline" size="sm" className="mt-3">
              <a href={runbook} target="_blank" rel="noopener noreferrer">{t("platform_distribution_runbook")}</a>
            </Button>
          </details>
        )}
        <NodeTaskProgress
          id={id}
          nodeTasks={nodeTasks}
          task={task}
          progressLoading={progress.loading}
          progressError={progress.error}
          hasPollError={hasPollError}
          available={available}
          busy={busy}
          onSelectId={setId}
          onRetry={(taskID) => void submit(() => api.retryNodeTask(taskID))}
        />
      </CardContent>
    </Card>
  );
}
