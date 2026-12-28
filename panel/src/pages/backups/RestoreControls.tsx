import { Checkbox } from "@/components/ui/checkbox";
import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { AlertTriangle, CheckCircle2, Loader2, RotateCcw, ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { InlineError } from "@/components/MessageLine";
import { RetryNote } from "@/components/RetryNote";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { softwareSummary } from "@/components/server-config/config.utils";
import { api, errorCode, humanizeError } from "@/lib/api";
import { wait } from "@/lib/clock";
import { retryTransient } from "@/lib/download";
import { formatAbsolute, formatBytes, formatRelative } from "@/lib/format";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import type { BackupView } from "@/lib/types";

const POLL_MS = 2500;
const MAX_POLLS = 360; // 15 min: a stop may wait for a notice, a live backup, the save and a grace period of 5 min

export interface RestoreTarget {
  name: string;
  label: string;
}

/** Stops the server only once the API has accepted everything but its running state; with `targets`, `serverName` is just the first choice. */
export function RestoreControls({
  serverName = "",
  backup,
  now,
  locale,
  onReloadStatus,
  buttonVariant = "destructive",
  targets,
  targetsError,
  onRetryTargets,
  restoring = true,
}: {
  serverName?: string;
  backup: BackupView;
  now: number;
  locale: string;
  onReloadStatus?: () => void;
  buttonVariant?: "destructive" | "outline";
  targets?: RestoreTarget[];
  targetsError?: unknown;
  onRetryTargets?: () => void;
  /** Whether the accepted restore is still underway; callers that cannot tell leave it out. */
  restoring?: boolean;
}) {
  const { t } = useTranslation("backups");
  const [picked, setPicked] = useState(serverName);
  const target = targets && !targets.some((s) => s.name === picked) ? "" : picked;
  const [open, setOpen] = useState(false);
  // submitting is set before the first await so a double-click cannot launch two restore chains
  const [submitting, setSubmitting] = useState(false);
  useUnsavedGuard(submitting, "restore");
  const [step, setStep] = useState<"stopping" | "restoring" | null>(null);
  const waitEnded = useRef(false);
  // set once the restore is enqueued; "snapshot" when a safety snapshot runs first
  const [done, setDone] = useState<"snapshot" | "direct" | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [safety, setSafety] = useState(true);
  const { t: ts } = useTranslation("servers");
  const targetQ = useAsync(() => (open && target ? api.status(target) : Promise.resolve(null)), [open, target]);
  const archived = backup.software;
  const current = targetQ.data?.software;
  const softwareDiffers =
    !!archived &&
    !!current &&
    (archived.type !== current.type || (archived.minecraftVersion ?? "") !== (current.minecraftVersion ?? ""));
  const diskLimit = targetQ.data?.disk?.limitBytes ?? 0;
  const exceedsQuota = diskLimit > 0 && backup.size_bytes >= diskLimit;

  // An ended restore is forgotten, so a later restore of another backup leaves this row alone.
  useEffect(() => {
    if (restoring) return () => setDone(null);
  }, [restoring]);

  if (done && restoring) {
    return (
      <div className="flex items-center gap-1.5 text-xs text-emerald-500 font-medium">
        <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
        <span>{t(done === "snapshot" ? "restore_snapshot_started_short" : "restore_started_short")}</span>
        {targets && (
          <Link to={`/servers/${encodeURIComponent(target)}/backups`} className="text-primary underline-offset-2 hover:underline">
            {t("restore_target_progress", { name: target })}
          </Link>
        )}
      </div>
    );
  }

  async function waitForStopped(): Promise<"stopped" | "stop_canceled" | "stop_timeout" | "wait_ended"> {
    for (let i = 0; i < MAX_POLLS; i++) {
      await wait(POLL_MS);
      const s = await retryTransient(async () => (waitEnded.current ? null : await api.status(target)));
      if (s === null || waitEnded.current) return "wait_ended";
      if (s.phase === "Stopped") return "stopped";
      if (s.desiredState === "Running") return "stop_canceled";
    }
    return "stop_timeout";
  }

  function endWait() {
    waitEnded.current = true;
    setStep(null);
  }

  // The first attempt doubles as the check: the API answers not_stopped only when nothing else blocks the restore.
  async function confirmRestore() {
    setSubmitting(true);
    setError(null);
    waitEnded.current = false;
    try {
      setStep("restoring");
      let res = await api.restoreBackup(target, backup.id, safety).catch((e: unknown) => {
        if (errorCode(e) !== "not_stopped") throw e;
        return null;
      });
      if (!res) {
        setStep("stopping");
        await api.stop(target);
        const outcome = await waitForStopped();
        if (outcome !== "stopped") {
          setError(t(outcome));
          return;
        }
        setStep("restoring");
        res = await api.restoreBackup(target, backup.id, safety);
      }
      setDone(res.safety_snapshot ? "snapshot" : "direct");
      setOpen(false);
    } catch (e) {
      setError(humanizeError(e));
    } finally {
      setSubmitting(false);
      setStep(null);
      onReloadStatus?.();
    }
  }

  const trigger = (
    <DialogTrigger asChild>
      <Button
        variant={buttonVariant}
        size="sm"
        className={buttonVariant === "outline" ? "hover:border-destructive/40 hover:text-destructive" : undefined}
      >
        <RotateCcw className="h-3.5 w-3.5" /> {t("restore_btn_short")}
      </Button>
    </DialogTrigger>
  );

  const dialogContent = (
    <DialogContent hideClose={submitting}>
      <DialogHeader>
        <DialogTitle>{t("restore_btn")}</DialogTitle>
        <DialogDescription>
          <span className="mb-2 block font-medium text-foreground">
            {t(targets ? "restore_which_archive" : "restore_which", {
              server: backup.server_name,
              relative: formatRelative(backup.created_at, now, locale),
              absolute: formatAbsolute(backup.created_at, locale),
              size: formatBytes(backup.size_bytes),
            })}
          </span>
          {t(safety ? "restore_confirm_safe" : "restore_confirm")}
        </DialogDescription>
      </DialogHeader>

      {!!targetsError && onRetryTargets && (
        <RetryNote message={t("restore_targets_failed", { reason: humanizeError(targetsError) })} onRetry={onRetryTargets} />
      )}
      {targets && (
        <div className="space-y-1.5">
          <Label htmlFor={`restore-target-${backup.id}`}>{t("restore_target_label")}</Label>
          {targets.length > 0 ? (
            <Select value={target} onValueChange={setPicked} disabled={submitting}>
              <SelectTrigger id={`restore-target-${backup.id}`}>
                <SelectValue placeholder={t("restore_target_placeholder")} />
              </SelectTrigger>
              <SelectContent>
                {targets.map((s) => (
                  <SelectItem key={s.name} value={s.name}>
                    {s.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          ) : (
            <p className="text-xs text-muted-foreground">
              {t("restore_target_none")}{" "}
              <Link to="/servers" className="text-primary underline-offset-2 hover:underline">
                {t("restore_target_create")}
              </Link>
            </p>
          )}
          <p className="text-xs text-muted-foreground">{t("restore_target_hint")}</p>
        </div>
      )}

      {archived && (
        <p className="text-xs text-muted-foreground">
          {t("restore_backup_software", { summary: softwareSummary(ts, archived) })}
        </p>
      )}
      {softwareDiffers && current && (
        <div className="flex items-start gap-2 rounded-md border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-amber-700 dark:text-amber-400">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <span>{t("restore_software_mismatch", { current: softwareSummary(ts, current) })}</span>
        </div>
      )}
      {exceedsQuota && (
        <div className="flex items-start gap-2 rounded-md border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-amber-700 dark:text-amber-400">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <span>{t("restore_exceeds_quota", { size: formatBytes(backup.size_bytes), limit: formatBytes(diskLimit) })}</span>
        </div>
      )}
      {!!targetQ.error && (
        <RetryNote message={t("restore_compare_failed", { reason: humanizeError(targetQ.error) })} onRetry={targetQ.reload} />
      )}

      <label
        className={cn(
          "flex cursor-pointer items-start gap-3 rounded-md border p-3 text-sm transition-colors",
          safety ? "border-primary/30 bg-primary/5" : "border-destructive/30 bg-destructive/5",
          submitting && "cursor-not-allowed opacity-60",
        )}
      >
        <Checkbox

          className="mt-0.5"
          checked={safety}
          disabled={submitting}
          onChange={(e) => setSafety(e.target.checked)}
        />
        <span className="flex flex-col gap-1">
          <span className="flex items-center gap-1.5 font-medium text-foreground">
            <ShieldCheck className="h-4 w-4 shrink-0 text-primary" />
            {t("safety_snapshot_label")}
          </span>
          <span className="text-xs text-muted-foreground">
            {t(safety ? "safety_snapshot_hint" : "safety_snapshot_off_hint")}
          </span>
        </span>
      </label>

      {step && (
        <div className="flex items-center gap-2 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 shrink-0 animate-spin" />
          <span className="min-w-0 flex-1">{step === "stopping" ? t("stopping") : t("restoring")}</span>
          {step === "stopping" && (
            <Button variant="outline" size="sm" onClick={endWait}>
              {t("stop_waiting")}
            </Button>
          )}
        </div>
      )}
      <InlineError message={error} />

      <ConfirmFooter
        onCancel={() => setOpen(false)}
        onConfirm={confirmRestore}
        disabled={!target}
        loading={submitting}
        cancelLabel={t("cancel")}
        confirmLabel={t(safety ? "restore_confirm_yes" : "restore_confirm_yes_unsafe")}
      />
    </DialogContent>
  );

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (submitting) return;
        if (next) setError(null);
        setOpen(next);
      }}
    >
      {trigger}
      {dialogContent}
    </Dialog>
  );
}
