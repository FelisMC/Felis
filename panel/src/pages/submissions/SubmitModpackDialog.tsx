import { useEffect, useRef, useState } from "react";
import { FileText, Loader2, Upload, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MessageLine } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, humanizeError } from "@/lib/api";
import { uploadContext } from "@/lib/contextUpload";
import { cn } from "@/lib/utils";
import { DEFAULT_CONTEXT_LIMIT, formatBytes } from "./mySubmissions.utils";

export function SubmitModpackDialog({
  open,
  onOpenChange,
  onSubmitted,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSubmitted: () => void;
}) {
  const { t } = useTranslation("submissions");
  const [displayName, setDisplayName] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [dragActive, setDragActive] = useState(false);
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [submitStep, setSubmitStep] = useState<"create" | "upload" | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [progress, setProgress] = useState<{ sent: number; total: number } | null>(null);
  // Reuse incomplete submissions and matching staged bytes on upload retry.
  const [pending, setPending] = useState<{ id: string; name: string; file: File; sent: number } | null>(null);
  const [contextLimit, setContextLimit] = useState<number | null>(null);
  const sentRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const prevOpen = useRef(false);

  useEffect(() => {
    api.submissionLimits().then((l) => setContextLimit(l.max_context_bytes), () => undefined);
  }, []);

  useEffect(() => {
    const opening = open && !prevOpen.current;
    prevOpen.current = open;
    if (opening && !pending) {
      setError(null);
      setDisplayName("");
      setFile(null);
    }
  }, [open, pending]);

  function validateAndSetFile(selectedFile: File | null) {
    setError(null);
    if (!selectedFile) {
      setFile(null);
      return;
    }
    if (!selectedFile.name.endsWith(".tar.gz")) {
      setError(t("error_file_type"));
      setFile(null);
      return;
    }
    const maxBytes = contextLimit ?? DEFAULT_CONTEXT_LIMIT;
    if (selectedFile.size > maxBytes) {
      setError(t("error_file_size", { size: formatBytes(selectedFile.size), limit: formatBytes(maxBytes) }));
      setFile(null);
      return;
    }
    setFile(selectedFile);
  }

  function handleDrag(e: React.DragEvent) {
    e.preventDefault();
    e.stopPropagation();
    if (e.type === "dragenter" || e.type === "dragover") {
      setDragActive(true);
    } else if (e.type === "dragleave") {
      setDragActive(false);
    }
  }

  function handleDrop(e: React.DragEvent) {
    e.preventDefault();
    e.stopPropagation();
    setDragActive(false);
    if (e.dataTransfer.files && e.dataTransfer.files[0]) {
      validateAndSetFile(e.dataTransfer.files[0]);
    }
  }

  async function handleFormSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    const trimmedName = pending ? pending.name : displayName.trim();
    if (!trimmedName) {
      setError(t("error_name_required"));
      return;
    }
    if (!file) {
      setError(t("error_file_required"));
      return;
    }

    setIsSubmitting(true);
    let target = pending;
    try {
      if (!target) {
        setSubmitStep("create");
        const sub = await api.createSubmission(trimmedName);
        target = { id: sub.id, name: trimmedName, file, sent: 0 };
      }

      setSubmitStep("upload");
      sentRef.current = 0;
      setProgress({ sent: 0, total: file.size });
      const controller = new AbortController();
      abortRef.current = controller;
      await uploadContext(target.id, file, {
        resume: pending !== null && pending.file === file,
        signal: controller.signal,
        onProgress: (sent, total, stored) => {
          sentRef.current = stored;
          setProgress({ sent, total });
        },
      });

      setPending(null);
      setDisplayName("");
      setFile(null);
      if (fileInputRef.current) fileInputRef.current.value = "";
      onOpenChange(false);
      onSubmitted();
    } catch (err) {
      if (target) {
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
          <p className="text-xs text-muted-foreground">{t("submit_card_desc")}</p>
        </DialogHeader>

        <form onSubmit={handleFormSubmit} className="space-y-4 pt-2">
          {error && <MessageLine kind="error" message={error} compact />}

          {pending && !isSubmitting && (
            <p role="status" className="rounded-md border border-border bg-muted/40 p-2.5 text-xs text-muted-foreground">
              {file === pending.file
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
              onChange={(e) => validateAndSetFile(e.target.files?.[0] || null)}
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
                        if (fileInputRef.current) fileInputRef.current.value = "";
                      }}
                    >
                      <X className="mr-1 h-3 w-3" />
                      {t("clear_btn")}
                    </Button>
                  )}
                </div>
              ) : (
                <>
                  <Upload className="h-8 w-8 text-muted-foreground/80 mb-2" />
                  <p className="text-xs font-medium text-foreground">{t("file_drag_hint")}</p>
                  <p className="text-[10px] text-muted-foreground/70 mt-1">
                    {t("file_hint", { limit: formatBytes(contextLimit ?? DEFAULT_CONTEXT_LIMIT, 0) })}
                  </p>
                </>
              )}
            </div>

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
            <Button
              type="submit"
              disabled={isSubmitting || !(pending ? pending.name : displayName.trim()) || !file}
              className="text-xs"
            >
              {isSubmitting ? (
                <>
                  <Loader2 className="mr-1.5 h-4 w-4 animate-spin" />
                  {submitStep === "create" ? t("submitting_create") : t("submitting_upload")}
                </>
              ) : (
                <>
                  <Upload className="mr-1.5 h-4 w-4" />
                  {pending && file === pending.file ? t("resume_btn") : t("submit_btn")}
                </>
              )}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
