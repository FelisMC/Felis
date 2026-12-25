import { useState } from "react";
import { Hourglass } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { MessageLine } from "@/components/MessageLine";
import { WorldLostConfirm } from "@/components/WorldLostConfirm";
import { api } from "@/lib/api";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { useAsyncAction } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import type { RetireState } from "@/lib/types";
import { cn } from "@/lib/utils";

/** RetiringBadge replaces the start/stop control, because nothing can start a server with a pending retirement. */
export function RetiringBadge({ retiring, className }: { retiring: RetireState; className?: string }) {
  const { t } = useTranslation("servers");
  return (
    <span
      title={t("retiring_badge_hint")}
      className={cn(
        "inline-flex items-center gap-1 rounded-full border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-xs font-medium text-amber-700 dark:text-amber-300",
        className,
      )}
    >
      <Hourglass className="h-3 w-3" />
      {retiring.delete ? t("retiring_badge_delete") : t("retiring_badge_release")}
    </span>
  );
}

/** IdleRemovalNotice announces when an idle server is archived and released. */
export function IdleRemovalNotice({ removalAt }: { removalAt: string }) {
  const { t, i18n } = useTranslation("servers");
  return (
    <div role="status" className="flex shrink-0 items-start gap-3 rounded-lg border border-amber-500/40 bg-amber-500/10 p-4 text-sm">
      <Hourglass className="mt-0.5 h-5 w-5 shrink-0 text-amber-600 dark:text-amber-400" />
      <div className="min-w-0 flex-1 space-y-1">
        <p className="font-medium text-foreground">{t("idle_removal_title")}</p>
        <p className="text-muted-foreground">{t("idle_removal_body", { when: formatAbsolute(removalAt, i18n.language) })}</p>
      </div>
    </div>
  );
}

function retiringBody(retiring: RetireState) {
  if (retiring.awaiting_offsite) return "retiring_body_offsite";
  if (retiring.world_lost) return "world_lost_confirmed";
  return retiring.delete ? "retiring_body_delete" : "retiring_body_release";
}

/** RetireNotice explains a pending retirement and how to cancel it. */
export function RetireNotice({
  name,
  nodeName,
  retiring,
  canCancel,
  onChanged,
}: {
  name: string;
  nodeName?: string;
  retiring: RetireState;
  canCancel: boolean;
  onChanged: () => void;
}) {
  const { t, i18n } = useTranslation("servers");
  const { isOwner } = useTier();
  const { run, busy, message } = useAsyncAction();
  const when = formatRelative(retiring.requested_at, Date.now(), i18n.language);

  function cancel() {
    void run(async () => {
      await api.cancelRetire(name);
      onChanged();
    });
  }

  return (
    <div
      role="status"
      className="flex shrink-0 flex-col gap-3 rounded-lg border border-amber-500/40 bg-amber-500/10 p-4 text-sm sm:flex-row sm:items-start"
    >
      <Hourglass className="mt-0.5 h-5 w-5 shrink-0 text-amber-600 dark:text-amber-400" />
      <div className="min-w-0 flex-1 space-y-1">
        <p className="font-medium text-foreground">
          {retiring.delete ? t("retiring_title_delete") : t("retiring_title_release")}
        </p>
        <p className="text-muted-foreground" title={formatAbsolute(retiring.requested_at, i18n.language)}>
          {t(retiringBody(retiring), { when })}
        </p>
        {!canCancel && <p className="text-xs text-muted-foreground">{t(retiring.delete ? "retiring_cancel_admin_only" : "retiring_cancel_owner_only")}</p>}
        {message && <MessageLine kind="error" message={message.text} compact />}
        {isOwner && retiring.delete && !retiring.awaiting_offsite && nodeName && (
          <WorldLostConfirm name={name} nodeName={nodeName} confirmed={retiring.world_lost === true} onChanged={onChanged} />
        )}
      </div>
      {canCancel && (
        <Button size="sm" variant="outline" className="shrink-0 self-start" onClick={cancel} loading={busy}>
          {t("retiring_cancel")}
        </Button>
      )}
    </div>
  );
}

type Mode = "release" | "delete" | "stop" | "kill";

/** DangerZone lists the actions that stop or remove a server, each with what it costs and its own confirmation. */
export function DangerZone({
  name,
  label,
  isAdmin,
  isOwner,
  canRelease,
  canDelete,
  canKill,
  onChanged,
}: {
  name: string;
  /** What the dialog calls the server: its display name, else its name. */
  label: string;
  isAdmin: boolean;
  isOwner: boolean;
  canRelease: boolean;
  canDelete: boolean;
  canKill: boolean;
  onChanged: () => void;
}) {
  const { t } = useTranslation("servers");
  const [mode, setMode] = useState<Mode | null>(null);
  const rows: { mode: Mode; title: string; body: string; destructive?: boolean }[] = [
    ...(canKill ? [{ mode: "kill" as const, title: t("kill"), body: t("kill_desc"), destructive: true }] : []),
    ...(isOwner ? [{ mode: "stop" as const, title: t("emergency_stop"), body: t("emergency_stop_desc") }] : []),
    ...(canRelease ? [{ mode: "release" as const, title: t("retire_release"), body: t("retire_card_desc") }] : []),
    ...(canDelete ? [{ mode: "delete" as const, title: t("retire_delete"), body: t("retire_delete_desc"), destructive: true }] : []),
  ];
  if (rows.length === 0) return null;

  async function kill() {
    await api.kill(name);
    onChanged();
  }

  return (
    <section aria-labelledby="server-danger-zone" className="overflow-hidden rounded-xl border border-destructive/40 bg-card">
      <h2 id="server-danger-zone" className="border-b border-destructive/20 px-5 py-3 text-sm font-semibold text-destructive">{t("settings_danger_zone")}</h2>
      <div className="divide-y divide-border">
        {rows.map((row) => (
          <div key={row.mode} className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 px-5 py-4">
            <div className="min-w-0 max-w-2xl space-y-1">
              <p className="text-sm font-medium">{row.title}</p>
              <p className="text-xs leading-relaxed text-muted-foreground">{row.body}</p>
            </div>
            <Button
              size="sm"
              variant={row.destructive ? "destructive" : "outline"}
              className={cn(!row.destructive && "border-destructive/40 text-destructive hover:bg-destructive/10 hover:text-destructive")}
              onClick={() => setMode(row.mode)}
            >
              {row.title}
            </Button>
          </div>
        ))}
      </div>
      <ConfirmDialog
        open={mode === "kill"}
        onOpenChange={(open) => !open && setMode(null)}
        title={t("kill_title", { name: label })}
        description={t("kill_warning")}
        confirmLabel={t("kill")}
        onConfirm={kill}
      />
      {mode === "stop" && <EmergencyStopDialog name={name} onClose={() => setMode(null)} onDone={onChanged} />}
      {(mode === "release" || mode === "delete") && (
        <RetireDialog name={name} label={label} mode={mode} isAdmin={isAdmin} onClose={() => setMode(null)} onDone={onChanged} />
      )}
    </section>
  );
}

function RetireDialog({
  name,
  label,
  mode,
  isAdmin,
  onClose,
  onDone,
}: {
  name: string;
  label: string;
  mode: "release" | "delete";
  isAdmin: boolean;
  onClose: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation("servers");
  const { run, busy, message } = useAsyncAction();
  const [typed, setTyped] = useState("");
  const del = mode === "delete";
  const confirmed = typed.trim() === name;

  function setOpen(open: boolean) {
    if (!open && !busy) onClose();
  }

  function confirm() {
    if (!confirmed || busy) return;
    void run(async () => {
      await api.retireServer(name, { confirm: name, delete: del });
      onClose();
      onDone();
    });
  }

  return (
    <Dialog open onOpenChange={setOpen}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{del ? t("retire_delete_title", { name: label }) : t("retire_release_title", { name: label })}</DialogTitle>
          <DialogDescription asChild>
            <ul className="list-disc space-y-1 pl-5 text-left">
              <li>{t("retire_step_stop")}</li>
              <li>{del ? t("retire_step_delete") : t("retire_step_release")}</li>
              <li>{isAdmin ? t("retire_step_cancel_admin") : t("retire_step_cancel_owner")}</li>
            </ul>
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-2">
          {label !== name && <p className="text-sm text-muted-foreground">{t("retire_target", { label, id: name })}</p>}
          <label htmlFor="retire-confirm" className="text-sm">
            {t("retire_confirm_label")} <code className="rounded bg-muted px-1 font-mono text-xs">{name}</code>
          </label>
          <Input
            id="retire-confirm"
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") confirm();
            }}
            autoComplete="off"
            spellCheck={false}
            className="font-mono"
          />
        </div>
        {message && <MessageLine kind="error" message={message.text} compact />}
        <ConfirmFooter
          onCancel={() => setOpen(false)}
          onConfirm={confirm}
          disabled={!confirmed}
          loading={busy}
          cancelLabel={t("access_cancel")}
          confirmLabel={del ? t("retire_confirm_delete") : t("retire_confirm_release")}
        />
      </DialogContent>
    </Dialog>
  );
}

function EmergencyStopDialog({ name, onClose, onDone }: { name: string; onClose: () => void; onDone: () => void }) {
  const { t } = useTranslation("servers");
  const { run, busy, message } = useAsyncAction();
  const accepted = message?.kind === "success";
  const failed = message?.kind === "error";

  function confirm() {
    void run(async () => {
      await api.emergencyStop(name);
      onDone();
    }, t("emergency_stop_accepted"));
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose(); }}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t("emergency_stop")}</DialogTitle>
          <DialogDescription>{t("emergency_stop_warning")}</DialogDescription>
        </DialogHeader>
        {message && <MessageLine kind={message.kind} message={message.text} compact={failed} />}
        {failed && <p className="text-sm text-muted-foreground">{t("emergency_stop_unknown")}</p>}
        <ConfirmFooter
          onCancel={onClose}
          onConfirm={confirm}
          disabled={accepted}
          loading={busy}
          cancelLabel={accepted ? t("common:close_sr") : t("access_cancel")}
          confirmLabel={t("emergency_stop")}
        />
      </DialogContent>
    </Dialog>
  );
}
