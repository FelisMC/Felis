import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { InlineError } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { formatBytes } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { SettingsBlocker } from "./config.utils";

export function ServerConfigFooter({
  inDialog,
  restartHint,
  uploaded,
  jarUploadSize,
  error,
  blocker,
  canSubmit,
  submitting,
  hasChanges,
  onDone,
  onDiscard,
  onSubmit,
}: {
  inDialog: boolean;
  /** Says when changes to a server that has already started take effect. */
  restartHint: string | null;
  uploaded: number | null;
  jarUploadSize: number | null;
  error: string | null;
  blocker: SettingsBlocker | null;
  canSubmit: boolean;
  submitting: boolean;
  hasChanges: boolean;
  onDone?: () => void;
  onDiscard: () => void;
  onSubmit: () => void;
}) {
  const { t } = useTranslation("servers");
  const uploading = uploaded !== null && jarUploadSize !== null;
  const notes = (
    <>
      {restartHint && (
        <p role="status" className="text-xs text-amber-700 dark:text-amber-300">
          {restartHint}
        </p>
      )}
      {uploading && (
        <p role="status" className="text-xs text-muted-foreground">
          {t("create_server_uploading", { sent: formatBytes(uploaded), total: formatBytes(jarUploadSize) })}
        </p>
      )}
    </>
  );

  if (inDialog) {
    return (
      <>
        {(restartHint || uploading) && <div className="space-y-1">{notes}</div>}
        <InlineError message={error} />
        {hasChanges && blocker && <p className="text-xs text-muted-foreground">{t(blocker)}</p>}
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
    );
  }
  if (!hasChanges && !error) return null;
  return (
    <div
      role="region"
      aria-label={t("settings_save_bar")}
      className={cn(
        "sticky bottom-4 z-10 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border",
        "bg-background/95 px-4 py-3 shadow-lg backdrop-blur-sm supports-backdrop-filter:bg-background/80",
      )}
    >
      <div className="min-w-0 flex-1 basis-64 space-y-1 text-sm">
        <InlineError message={error} />
        {hasChanges && (blocker || !error) && (
          <p className="text-muted-foreground">{t(blocker ?? "settings_unsaved")}</p>
        )}
        {notes}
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
  );
}
