import { useTranslation } from "react-i18next";
import { AlertCircle, CheckCircle2, FileArchive, Loader2, Trash2, Upload, X, type LucideIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { MessageLine } from "@/components/MessageLine";
import { humanizeError } from "@/lib/api";
import { formatBytes } from "@/lib/format";
import type { FileOp } from "@/lib/types";
import { cn } from "@/lib/utils";
import { opErrorText } from "./opText";

const OP_ICONS: Partial<Record<FileOp["op"], LucideIcon>> = { upload: Upload, delete: Trash2 };

interface Props {
  ops: readonly FileOp[];
  /** Why the latest read of the ops failed, if it did. */
  error: unknown;
  onDismiss: (id: string) => void;
  /** Opens the list of files an extraction stopped short of replacing. */
  onConflicts: (op: FileOp) => void;
  /** Ends a download from a URL that is still receiving, or an operation that has not started. */
  onCancel: (id: string) => void;
}

export function FileOps({ ops, error, onDismiss, onConflicts, onCancel }: Props) {
  const { t } = useTranslation("files");
  if (ops.length === 0 && error == null) return null;

  return (
    <section aria-labelledby="file-ops-title" className="border-b border-border bg-muted/20">
      <p id="file-ops-title" className="px-4 pt-3 text-sm font-medium">{t("ops_label")}</p>
      {error != null && (
        <div className="px-4 pt-3">
          <MessageLine kind="error" message={t("ops_refresh_failed", { reason: humanizeError(error) })} compact />
        </div>
      )}
      <ul className="divide-y divide-border/60 px-4 py-1">
        {ops.map((op) => (
          <OpRow
            key={op.id}
            op={op}
            onDismiss={() => onDismiss(op.id)}
            onConflicts={() => onConflicts(op)}
            onCancel={() => onCancel(op.id)}
          />
        ))}
      </ul>
    </section>
  );
}

interface OpRowProps {
  op: FileOp;
  onDismiss: () => void;
  onConflicts: () => void;
  onCancel: () => void;
}

function OpRow({ op, onDismiss, onConflicts, onCancel }: OpRowProps) {
  const { t } = useTranslation("files");
  const title = t(`op_${op.op}`, { path: op.path });
  const Kind = OP_ICONS[op.op] ?? FileArchive;
  const counted = op.total > 0;
  const percent = counted ? Math.min(100, Math.floor((op.done * 100) / op.total)) : 0;
  const failure = op.error ?? { code: "job_failed", message: "" };
  const conflicts = op.state === "failed" && failure.code === "file_exists" && op.op !== "upload";
  const waiting = op.state === "running" && op.op !== "delete" && !op.receiving && op.done === 0 && op.total === 0;

  let status: string;
  if (op.state === "running" && counted) {
    status = t("op_progress", { done: formatBytes(op.done), total: formatBytes(op.total), percent });
  } else if (op.state === "running" && op.op === "delete") {
    status = t("op_deleting");
  } else if (op.state === "running") {
    status = op.done > 0 ? t("op_progress_unsized", { done: formatBytes(op.done) }) : t("op_preparing");
  } else if (op.state === "succeeded") {
    if (op.op === "unzip") {
      status = t("op_unzip_done", { count: op.files ?? 0, bytes: formatBytes(op.bytes ?? 0) });
    } else {
      status = t(op.op === "upload" ? "op_upload_done" : "op_task_done");
    }
  } else {
    status = opErrorText(op.op, failure);
  }

  let icon = <AlertCircle className="h-4 w-4 text-destructive" />;
  if (op.state === "running") {
    icon = <Loader2 className="h-4 w-4 animate-spin text-primary" />;
  } else if (op.state === "succeeded") {
    icon = <CheckCircle2 className="h-4 w-4 text-emerald-500" />;
  }

  return (
    <li className="py-2">
      <div className="flex items-start gap-2.5">
        <span className="mt-0.5 shrink-0">{icon}</span>
        <div className="min-w-0 flex-1">
          <p className="flex min-w-0 items-center gap-1.5">
            <Kind className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate font-mono text-xs" title={op.path}>
              {title}
            </span>
          </p>
          <p
            className={cn(
              "mt-0.5 wrap-break-word text-xs tabular-nums",
              op.state === "failed" ? "text-destructive" : "text-muted-foreground",
            )}
          >
            {status}
          </p>
          {op.state === "succeeded" && !!op.skipped && (
            <p className="mt-0.5 text-xs text-muted-foreground">{t("op_zip_skipped", { count: op.skipped })}</p>
          )}
          {op.state === "succeeded" && !!op.withheld && (
            <p className="mt-0.5 text-xs text-muted-foreground">{t("op_zip_withheld", { count: op.withheld })}</p>
          )}
          {op.state === "failed" && failure.recovery_paths && failure.recovery_paths.length > 0 && (
            <ul aria-label={t("recovery_paths")} className="mt-1 grid gap-1 break-all font-mono text-xs">
              {failure.recovery_paths.map((path) => <li key={path}>{path}</li>)}
            </ul>
          )}
          {op.state === "running" && (
            <div
              role="progressbar"
              aria-label={t("op_progress_label", { path: op.path })}
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={counted ? percent : undefined}
              className="mt-1.5 h-1 w-full overflow-hidden rounded-full bg-muted"
            >
              <div
                className={cn(
                  "h-full rounded-full bg-primary transition-[width] duration-300 ease-out",
                  !counted && "w-full animate-pulse",
                )}
                style={counted ? { width: `${percent}%` } : undefined}
              />
            </div>
          )}
        </div>
        {(op.receiving || waiting) && (
          <Button size="sm" variant="outline" className="h-7 shrink-0 text-xs" onClick={onCancel}>
            {t(op.receiving ? "op_cancel" : "op_cancel_waiting")}
          </Button>
        )}
        {op.state !== "running" && (
          <div className="flex shrink-0 items-center gap-1">
            {conflicts && (
              <Button size="sm" variant="outline" className="h-7 text-xs" onClick={onConflicts}>
                {t("op_conflicts")}
              </Button>
            )}
            <Button
              size="sm"
              variant="ghost"
              className="h-7 w-7 p-0"
              onClick={onDismiss}
              aria-label={t("op_dismiss", { path: op.path })}
              title={t("op_dismiss", { path: op.path })}
            >
              <X className="h-3.5 w-3.5" />
            </Button>
          </div>
        )}
      </div>
    </li>
  );
}
