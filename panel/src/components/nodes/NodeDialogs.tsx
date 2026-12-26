import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { InlineConfirm } from "@/components/InlineConfirm";
import { InlineError } from "@/components/MessageLine";
import { api, humanizeError, isNotFound } from "@/lib/api";
import { isJobFailed } from "@/lib/domain";
import { useAsync, useAsyncAction, usePolling } from "@/lib/hooks";

export function UnfenceController({ node, onChanged }: { node: string; onChanged: () => void }) {
  const { t } = useTranslation("servers");
  const [confirming, setConfirming] = useState(false);
  const [taskID, setTaskID] = useState<string | null>(null);
  const progress = useAsync(() => (taskID ? api.nodeTask(taskID) : Promise.resolve(null)), [taskID], { coalesce: true });
  const failed = isJobFailed(progress.data?.state);
  const started = !!taskID && !failed && !isNotFound(progress.error);
  usePolling(progress.reload, started ? 3_000 : null);
  const { run, busy, message } = useAsyncAction();
  function unfence() {
    void run(async () => {
      const task = await api.startNodeTask({ action: "unfence", name: node, confirmMaintenance: true });
      setTaskID(task.id);
      setConfirming(false);
      onChanged();
    });
  }
  function renderUnfenceStatus() {
    if (started) return <p role="status" className="text-muted-foreground">{t("node_unfence_started")}</p>;
    if (!confirming) {
      return <Button variant="outline" size="sm" onClick={() => setConfirming(true)}>{t("node_unfence")}</Button>;
    }
    return (
      <div className="min-w-60 space-y-2 rounded-md border p-3 text-left">
        <p className="text-muted-foreground">{t("node_unfence_confirm")}</p>
        <InlineConfirm
          open
          confirming={busy}
          onConfirm={unfence}
          onCancel={() => setConfirming(false)}
          confirmLabel={t("node_unfence")}
          cancelLabel={t("common:cancel")}
          confirmVariant="default"
          className="flex justify-end gap-2"
        />
      </div>
    );
  }
  return <div className="basis-full space-y-2">
    {renderUnfenceStatus()}
    {failed && !confirming && <InlineError message={t("node_unfence_failed", { error: progress.data?.error ?? "" })} />}
    <InlineError message={message?.text} />
  </div>;
}

export function MigrationDialog({ name, nodeName, stopped, onChanged }: {
  name: string; nodeName?: string; stopped: boolean; onChanged: () => void;
}) {
  const { t } = useTranslation("servers");
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const { run, busy, message } = useAsyncAction();
  const [confirmAbort, setConfirmAbort] = useState(false);
  const nodes = useAsync(() => open ? api.nodes() : Promise.resolve(null), [open]);
  const controllerName = nodes.data?.find((n) => n.role === "controller")?.name;
  const progress = useAsync(async () => {
    if (!open) return null;
    try { return await api.migration(name); }
    catch (e) { if (isNotFound(e)) return null; throw e; }
  }, [open, name], { coalesce: true });
  usePolling(() => { if (open) progress.reload(); }, 3_000);
  const op = progress.data;
  const failed = op?.state === "failed";
  const abortKey = op?.kind === "failover" ? "failover_abort" : "migration_abort";
  const active = !!op && !failed && op.state !== "succeeded" && op.state !== "aborted";
  // A server without a node runs on the controller.
  const current = nodeName || controllerName;
  const workers = (nodes.data ?? []).filter((n) => n.ready && !n.fenced && ((n.approved && n.role === "worker") || n.role === "controller") && n.name !== current);
  function apply(action: () => Promise<unknown>) {
    void run(async () => {
      await action();
      setConfirmAbort(false);
      progress.reload();
      onChanged();
    });
  }
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild><Button size="sm" variant="outline">{t("migration")}</Button></DialogTrigger>
      <DialogContent>
        <DialogHeader><DialogTitle>{t("migration")}</DialogTitle><DialogDescription>{t("migration_hint")}</DialogDescription></DialogHeader>
        {nodeName && <p className="text-sm">{t("node")}: {nodeName}</p>}
        {op && <div className="space-y-1 text-sm" role="status">
          <p>{op.sourceNode} → {op.targetNode}</p>
          <p>{t(op.kind === "failover" ? `failover_state_${op.state}` : `migration_state_${op.state}`, { defaultValue: op.state, target: op.targetNode })}</p>
          <code className="block text-xs break-all">{op.id}</code>
          {op.error && <InlineError message={op.error} />}
        </div>}
        {!!progress.error && <InlineError message={humanizeError(progress.error)} />}
        {!!nodes.error && <InlineError message={humanizeError(nodes.error)} />}
        <Label htmlFor={`target-${name}`}>{t("node_choose")}</Label>
        <Select value={target} onValueChange={setTarget} disabled={active || busy || failed}>
          <SelectTrigger id={`target-${name}`}><SelectValue placeholder={t("node_choose")} /></SelectTrigger>
          <SelectContent>
            {workers.map((n) => (
              <SelectItem key={n.name} value={n.name}>
                {n.role === "controller" ? t("failover_target_controller", { name: n.name }) : n.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {!stopped && <p className="text-sm text-muted-foreground">{t("migration_stop")}</p>}
        <InlineError message={message?.text} />
        {op?.state === "failed" ? (
          <div className="space-y-3">
            <div className="flex flex-wrap gap-2">
              <Button onClick={() => apply(() => api.retryMigration(name, op.id))} disabled={!stopped || busy || confirmAbort}>
                {t("common:try_again")}
              </Button>
              {!confirmAbort && (
                <Button variant="outline" onClick={() => setConfirmAbort(true)} disabled={busy}>{t(abortKey)}</Button>
              )}
            </div>
            {confirmAbort && (
              <div className="space-y-2 rounded-md border p-3">
                <p className="text-sm text-muted-foreground">{t(`${abortKey}_confirm`)}</p>
                <InlineConfirm
                  open
                  confirming={busy}
                  onConfirm={() => apply(() => api.abortMigration(name, op.id))}
                  onCancel={() => setConfirmAbort(false)}
                  confirmLabel={t(abortKey)}
                  cancelLabel={t("common:cancel")}
                  className="flex justify-end gap-2"
                />
              </div>
            )}
          </div>
        ) : (
          <Button
            onClick={() => apply(() => api.migrateServer(name, target))}
            disabled={!stopped || active || busy || !progress.updatedAt || !!progress.error || !workers.some((n) => n.name === target)}
          >
            {t("migration_start")}
          </Button>
        )}
      </DialogContent>
    </Dialog>
  );
}
