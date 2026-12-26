import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { InlineError } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { formatBytes } from "@/lib/format";
import type { Phase } from "@/lib/types";
import { cn } from "@/lib/utils";

const KEEPS_POD: ReadonlySet<Phase | undefined> = new Set(["Running", "Hibernating", "Hibernated"]);

export function ServerConfigFooter({
  inDialog,
  appliesAtRestart,
  restartHint,
  currentPhase,
  uploaded,
  jarUploadSize,
  error,
  canSubmit,
  submitting,
  hasChanges,
  onDone,
  onDiscard,
  onSubmit,
}: {
  inDialog: boolean;
  appliesAtRestart: boolean;
  /** Says when changes to a running server take effect. */
  restartHint: string;
  currentPhase?: Phase;
  uploaded: number | null;
  jarUploadSize: number | null;
  error: string | null;
  canSubmit: boolean;
  submitting: boolean;
  hasChanges: boolean;
  onDone?: () => void;
  onDiscard: () => void;
  onSubmit: () => void;
}) {
  const { t } = useTranslation("servers");
  const showRestartHint = appliesAtRestart && KEEPS_POD.has(currentPhase);
  const showUploadProgress = uploaded !== null && jarUploadSize !== null;

  return (
    <>
      {(showRestartHint || showUploadProgress) && (
        <div className="space-y-1">
          {showRestartHint && (
            <p role="status" className="text-xs text-amber-700 dark:text-amber-300">
              {restartHint}
            </p>
          )}
          {showUploadProgress && (
            <p role="status" className="text-xs text-muted-foreground">
              {t("create_server_uploading", { sent: formatBytes(uploaded), total: formatBytes(jarUploadSize) })}
            </p>
          )}
        </div>
      )}

      {inDialog ? (
        <>
          <InlineError message={error} />
          <ConfirmFooter
            onCancel={() => onDone?.()}
            onConfirm={onSubmit}
            disabled={!canSubmit}
            loading={submitting}
            cancelLabel={t("create_server_cancel")}
            confirmLabel={t("edit_server_submit")}
            confirmVariant="default"
          />
        </>
      ) : (
        (hasChanges || error) && (
          <div
            role="region"
            aria-label={t("settings_save_bar")}
            className={cn(
              "sticky bottom-4 z-10 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border",
              "bg-background/95 px-4 py-3 shadow-lg backdrop-blur-sm supports-backdrop-filter:bg-background/80",
            )}
          >
            <div className="min-w-0 text-sm">
              {error ? <InlineError message={error} /> : <span className="text-muted-foreground">{t("settings_unsaved")}</span>}
            </div>
            <div className="flex gap-2">
              <Button type="button" variant="outline" disabled={submitting} onClick={onDiscard}>
                {t("settings_discard")}
              </Button>
              <Button type="button" disabled={!canSubmit} loading={submitting} onClick={onSubmit}>
                {t("edit_server_submit")}
              </Button>
            </div>
          </div>
        )
      )}
    </>
  );
}
