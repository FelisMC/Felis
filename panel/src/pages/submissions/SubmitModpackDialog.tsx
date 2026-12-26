import { useEffect, useRef, useState } from "react";
import { FileText, Upload, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MessageLine } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, errorCode, humanizeError } from "@/lib/api";
import { DEFAULT_REGISTRY } from "@/lib/config";
import { uploadContext } from "@/lib/contextUpload";
import { formatBytes } from "@/lib/format";
import { useAsync, useUnsavedGuard } from "@/lib/hooks";
import type { Submission } from "@/lib/types";
import { cn } from "@/lib/utils";

type SubmitStep = "create" | "upload";

const MAX_NAME_LENGTH = 200;

function submitLabelKey(step: SubmitStep | null, resuming: boolean) {
  if (step === "create") return "submitting_create";
  if (step === "upload") return "submitting_upload";
  return resuming ? "resume_btn" : "submit_btn";
}

export function SubmitModpackDialog({
  open,
  unfinished,
  onOpenChange,
  onSubmitted,
}: {
  open: boolean;
  unfinished: Submission | null;
  onOpenChange: (open: boolean) => void;
  onSubmitted: () => void;
}) {
  const { t } = useTranslation("submissions");
  const [displayName, setDisplayName] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [dragActive, setDragActive] = useState(false);
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [submitStep, setSubmitStep] = useState<SubmitStep | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [progress, setProgress] = useState<{ sent: number; total: number } | null>(null);
  // Reuse incomplete submissions and matching staged bytes on upload retry.
  const [pending, setPending] = useState<{ id: string; name: string; file: File | null; sent: number } | null>(null);
  const limitsQ = useAsync(() => api.submissionLimits(), []);
  const sentRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const prevOpen = useRef(false);
  const maxContextBytes = limitsQ.data?.max_context_bytes;
  const submitName = pending ? pending.name : displayName.trim();
  const resuming = pending !== null && file !== null && file === pending.file;
  useUnsavedGuard(isSubmitting, "upload");

  // Leaving the page stops the upload.
  useEffect(() => () => abortRef.current?.abort(), []);

  useEffect(() => {
    const opening = open && !prevOpen.current;
    prevOpen.current = open;
    if (!opening || (unfinished && unfinished.id === pending?.id)) return;
    setError(null);
    setDisplayName("");
    setFile(null);
    setPending(unfinished && { id: unfinished.id, name: unfinished.display_name, file: null, sent: 0 });
  }, [open, pending, unfinished]);

  function validateAndSetFile(selectedFile: File) {
    setError(null);
    if (!selectedFile.name.endsWith(".tar.gz")) {
      setError(t("error_file_type"));
      setFile(null);
      return;
    }
    if (maxContextBytes !== undefined && selectedFile.size > maxContextBytes) {
      setError(t("error_file_size", { size: formatBytes(selectedFile.size), limit: formatBytes(maxContextBytes) }));
      setFile(null);
      return;
    }
    setFile(selectedFile);
  }

  function handleDrag(e: React.DragEvent) {
    e.preventDefault();
    e.stopPropagation();
    setDragActive(!isSubmitting && e.type !== "dragleave");
  }

  function handleFileChange(e: React.ChangeEvent<HTMLInputElement>) {
    const picked = e.target.files?.[0];
    // An empty input reports the next choice even when it is the same file.
    e.target.value = "";
    if (picked) validateAndSetFile(picked);
  }

  function handleDrop(e: React.DragEvent) {
    e.preventDefault();
    e.stopPropagation();
    setDragActive(false);
    const dropped = e.dataTransfer.files[0];
    if (dropped && !isSubmitting) validateAndSetFile(dropped);
  }

  async function handleFormSubmit(e: React.SubmitEvent) {
    e.preventDefault();
    setError(null);
    if (!submitName) {
      setError(t("error_name_required"));
      return;
    }
    if (!file) {
      setError(t("error_file_required"));
      return;
    }

    const controller = new AbortController();
    abortRef.current = controller;
    setIsSubmitting(true);
    let target = pending;
    try {
      if (!target) {
        setSubmitStep("create");
        const sub = await api.createSubmission(submitName);
        target = { id: sub.id, name: submitName, file, sent: 0 };
      }

      setSubmitStep("upload");
      sentRef.current = 0;
      setProgress({ sent: 0, total: file.size });
      await uploadContext(target.id, file, {
        resume: resuming,
        signal: controller.signal,
        onProgress: (sent, total, stored) => {
          sentRef.current = stored;
          setProgress({ sent, total });
        },
      });

      setPending(null);
      setDisplayName("");
      setFile(null);
      onOpenChange(false);
      onSubmitted();
    } catch (err) {
      if (errorCode(err) === "not_found") {
        setPending(null);
        onSubmitted();
      } else if (target) {
        setPending({ ...target, file, sent: sentRef.current });
        if (!pending) onSubmitted();
      }
      const paused = err instanceof DOMException && err.name === "AbortError";
      setError(paused ? null : humanizeError(err));
    } finally {
      abortRef.current = null;
      setIsSubmitting(false);
      setSubmitStep(null);
      setProgress(null);
    }
  }

  const percent = progress && progress.total > 0 ? Math.floor((progress.sent * 100) / progress.total) : 0;

  return (
    <Dialog open={open} onOpenChange={(next) => !isSubmitting && onOpenChange(next)}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("submit_card_title")}</DialogTitle>
          <DialogDescription>{t("submit_card_desc")}</DialogDescription>
        </DialogHeader>

        <form onSubmit={handleFormSubmit} className="space-y-4 pt-2">
          {error && <MessageLine kind="error" message={error} compact />}

          {pending && !isSubmitting && (
            <p role="status" className="rounded-md border border-border bg-muted/40 p-2.5 text-xs text-muted-foreground">
              {resuming
                ? t("resume_hint", { name: pending.name, sent: formatBytes(pending.sent) })
                : t("restart_hint", { name: pending.name })}
            </p>
          )}

          <div className="space-y-2">
            <Label htmlFor="displayName">
              {t("display_name_label")} <span className="text-destructive">*</span>
            </Label>
            <Input
              id="displayName"
              placeholder={t("display_name_placeholder")}
              maxLength={MAX_NAME_LENGTH}
              value={pending ? pending.name : displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              disabled={isSubmitting || !!pending}
              required
            />
          </div>

          <div className="space-y-2">
            <Label htmlFor="submission-file">
              {t("file_label")} <span className="text-destructive">*</span>
            </Label>
            <input
              id="submission-file"
              type="file"
              ref={fileInputRef}
              onChange={handleFileChange}
              accept=".tar.gz"
              className="peer sr-only"
              disabled={isSubmitting}
            />
            <div
              onDragEnter={handleDrag}
              onDragOver={handleDrag}
              onDragLeave={handleDrag}
              onDrop={handleDrop}
              onClick={() => !isSubmitting && fileInputRef.current?.click()}
              className={cn(
                "flex flex-col items-center justify-center border border-dashed rounded-lg p-6 text-center cursor-pointer transition-colors min-h-[140px]",
                "peer-focus-visible:ring-2 peer-focus-visible:ring-ring peer-focus-visible:ring-offset-2 peer-focus-visible:ring-offset-background",
                dragActive ? "border-primary bg-primary/5" : "border-border hover:bg-muted/30",
                isSubmitting && "opacity-50 cursor-not-allowed",
              )}
            >
              {file ? (
                <div className="flex flex-col items-center gap-2">
                  <FileText className="h-8 w-8 text-primary" />
                  <p className="text-xs font-medium text-foreground max-w-[240px] truncate" title={file.name}>
                    {file.name}
                  </p>
                  <p className="text-[10px] text-muted-foreground">{formatBytes(file.size)}</p>
                  {!isSubmitting && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="h-6 px-2 text-[10px] text-rose-500 hover:text-rose-600 hover:bg-rose-500/10 mt-1"
                      onClick={(e) => {
                        e.stopPropagation();
                        setFile(null);
                      }}
                    >
                      <X />
                      {t("clear_btn")}
                    </Button>
                  )}
                </div>
              ) : (
                <>
                  <Upload className="h-8 w-8 text-muted-foreground/80 mb-2" />
                  <p className="text-xs font-medium text-foreground">{t("file_drag_hint")}</p>
                  {maxContextBytes !== undefined && (
                    <p className="text-[10px] text-muted-foreground/70 mt-1">
                      {t("file_hint", { limit: formatBytes(maxContextBytes) })}
                    </p>
                  )}
                </>
              )}
            </div>

            <p className="break-words text-xs text-muted-foreground">
              {t("build_environment_hint", { registry: limitsQ.data?.registry ?? DEFAULT_REGISTRY })}
            </p>

            {progress && (
              <div className="space-y-1.5 pt-1">
                <div
                  role="progressbar"
                  aria-label={t("upload_progress_label")}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={percent}
                  className="h-1.5 w-full overflow-hidden rounded-full bg-muted"
                >
                  <div
                    className="h-full rounded-full bg-primary transition-[width] duration-300 ease-out"
                    style={{ width: `${percent}%` }}
                  />
                </div>
                <p className="flex justify-between text-[10px] text-muted-foreground tabular-nums">
                  <span>{t("upload_progress", { sent: formatBytes(progress.sent), total: formatBytes(progress.total) })}</span>
                  <span>{percent}%</span>
                </p>
              </div>
            )}
          </div>

          <DialogFooter className="gap-2 pt-2">
            {submitStep === "upload" ? (
              <Button type="button" variant="outline" onClick={() => abortRef.current?.abort()} className="text-xs">
                {t("pause_btn")}
              </Button>
            ) : (
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
                disabled={isSubmitting}
                className="text-xs"
              >
                {t("common:cancel")}
              </Button>
            )}
            <Button type="submit" loading={isSubmitting} disabled={!submitName || !file} className="text-xs">
              {!isSubmitting && <Upload />}
              {t(submitLabelKey(submitStep, resuming))}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
