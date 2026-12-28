import { lazy, Suspense, type ReactNode } from "react";
import { AlertTriangle, Download, FileArchive, Loader2, RefreshCw, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ServerPropertiesEditor } from "@/components/files/ServerPropertiesEditor";
import { touchesWorld } from "@/components/files/worldPaths";
import { YamlConfigEditor } from "@/components/files/YamlConfigEditor";
import { YAML_FIELDS } from "@/components/files/yamlFields";
import { InlineConfirm } from "@/components/InlineConfirm";
import { MessageLine } from "@/components/MessageLine";
import { Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatBytes } from "@/lib/format";
import type { ActionMessage } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import { MAX_READ_BYTES, MAX_WRITE_BYTES, overwriteEdits, unreadableText, type OpenFile } from "./serverFiles.utils";
import type { DownloadTarget } from "./useFileActions";

const TextFileEditor = lazy(() =>
  import("@/components/files/TextFileEditor").then((m) => ({ default: m.TextFileEditor })),
);

export function FileEditorDialog({
  name,
  readOnly,
  open,
  opening,
  live,
  worldDirs,
  saving,
  reloading,
  dirty,
  dirtyBytes,
  tooLarge,
  invalidConfig,
  changing,
  downloading,
  confirmDiscard,
  msg,
  needsWorldConfirmation,
  worldConfirmation,
  onRequestClose,
  onDiscardEdits,
  onCancelDiscard,
  onTextChange,
  onSave,
  onReloadOpen,
  onValidityChange,
  onDownload,
}: {
  name: string;
  readOnly: boolean;
  open: OpenFile | null;
  opening: string | null;
  live: boolean;
  worldDirs: string[] | null;
  saving: boolean;
  reloading: boolean;
  dirty: boolean;
  dirtyBytes: number;
  tooLarge: boolean;
  invalidConfig: boolean;
  changing: boolean;
  downloading: string | null;
  confirmDiscard: boolean;
  msg: ActionMessage | null;
  needsWorldConfirmation: (paths: readonly string[]) => boolean;
  worldConfirmation: (id: string) => ReactNode;
  onRequestClose: () => void;
  onDiscardEdits: () => void;
  onCancelDiscard: () => void;
  onTextChange: (text: string) => void;
  onSave: (overwrite?: boolean) => void;
  onReloadOpen: () => void;
  onValidityChange: (valid: boolean) => void;
  onDownload: (target: DownloadTarget) => void;
}) {
  const { t } = useTranslation("files");
  const keepsOtherChanges = open?.conflict === true && overwriteEdits(open) !== null;

  function sizeText(file: OpenFile) {
    if (tooLarge) return t("too_large", { limit: formatBytes(MAX_WRITE_BYTES) });
    if (file.editable && !readOnly) return `${formatBytes(dirtyBytes)} · UTF-8 · Ctrl/⌘ S`;
    return formatBytes(file.size ?? 0);
  }

  function renderEditorBody(file: OpenFile) {
    const writable = file.editable && !readOnly;
    if (writable && file.path === "server.properties") {
      return (
        <ServerPropertiesEditor
          key={file.path}
          server={name}
          value={file.text}
          original={file.original}
          onChange={onTextChange}
          onSave={() => onSave()}
          onValidityChange={onValidityChange}
          disabled={saving || reloading}
        />
      );
    }
    if (writable && YAML_FIELDS[file.path]) {
      return (
        <YamlConfigEditor
          key={file.path}
          path={file.path}
          value={file.text}
          original={file.original}
          onChange={onTextChange}
          onSave={() => onSave()}
          onValidityChange={onValidityChange}
          disabled={saving || reloading}
        />
      );
    }
    if (file.editable) {
      return (
        <Suspense fallback={<Loading />}>
          <TextFileEditor
            path={file.path}
            value={file.text}
            label={t("file_content")}
            readOnly={readOnly || saving || reloading}
            onChange={onTextChange}
            onSave={() => onSave()}
          />
        </Suspense>
      );
    }
    const { title, hint } = unreadableText(file, readOnly);
    return (
      <div className="flex min-h-52 flex-col items-center justify-center gap-3 rounded-md border border-border bg-muted/20 px-6 py-8 text-center">
        <FileArchive className="h-9 w-9 text-muted-foreground" />
        <p className="font-medium">{t(title)}</p>
        <p className="max-w-md text-sm text-muted-foreground">{t(hint, { limit: formatBytes(MAX_READ_BYTES) })}</p>
        <Button
          variant="outline"
          disabled={changing}
          onClick={() => onDownload({ path: file.path, is_dir: false })}
        >
          {downloading === file.path ? <Loader2 className="animate-spin" /> : <Download />}
          {t("download_file")}
        </Button>
      </div>
    );
  }

  return (
    <Dialog open={open !== null || opening !== null} onOpenChange={(v) => !v && onRequestClose()}>
      <DialogContent className="max-w-4xl">
        <DialogHeader>
          <DialogTitle className="break-all font-mono text-sm">{opening ?? open?.path}</DialogTitle>
        </DialogHeader>
        {opening !== null && (
          <div role="status" className="flex h-[30vh] items-center justify-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-5 w-5 animate-spin text-primary" />
            {t("opening_file")}
          </div>
        )}
        {open && (
          <>
            {live && open.editable && !readOnly && (!worldDirs || touchesWorld(open.path, worldDirs)) && worldConfirmation("editor-world-confirm")}
            {open.conflict && (
              <Callout tone="warning" className="gap-3">
                <div className="flex items-start gap-2">
                  <AlertTriangle className="mt-px h-4 w-4 shrink-0" />
                  <div>
                    <p className="text-sm font-medium">{t("conflict_title")}</p>
                    <p className="mt-0.5 text-foreground/80">{t(keepsOtherChanges ? "paper_global_conflict" : "conflict_body")}</p>
                  </div>
                </div>
                <div className="flex flex-wrap gap-2 pl-6">
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={onReloadOpen}
                    disabled={saving || reloading}
                    title={t("conflict_reload_hint")}
                  >
                    {reloading ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
                    {t("conflict_reload")}
                  </Button>
                  <Button
                    size="sm"
                    variant="destructive"
                    onClick={() => onSave(true)}
                    disabled={saving || reloading || tooLarge || invalidConfig || needsWorldConfirmation([open.path])}
                    title={keepsOtherChanges ? undefined : t("conflict_overwrite_hint")}
                  >
                    {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
                    {t("conflict_overwrite")}
                  </Button>
                </div>
              </Callout>
            )}
            {open.error && <MessageLine kind="error" message={open.error} />}
            {renderEditorBody(open)}
            {!open.editable && msg && <MessageLine kind={msg.kind} message={msg.text} />}
            <DialogFooter className="items-center gap-2 sm:justify-between">
              <span className={cn("text-xs", tooLarge ? "text-destructive" : "text-muted-foreground")}>
                {sizeText(open)}
              </span>
              {confirmDiscard ? (
                <div role="alert" className="flex flex-wrap items-center justify-end gap-2">
                  <span className="text-sm font-medium">{t("discard_prompt")}</span>
                  <InlineConfirm
                    open
                    confirming={false}
                    onConfirm={onDiscardEdits}
                    onCancel={onCancelDiscard}
                    confirmLabel={t("discard")}
                    cancelLabel={t("keep_editing")}
                    size="default"
                    className="flex items-center gap-2"
                  />
                </div>
              ) : (
                <div className="flex items-center gap-2">
                  <Button variant="outline" onClick={onRequestClose} disabled={saving || reloading}>
                    {t("common:cancel")}
                  </Button>
                  {open.editable && !readOnly && (
                    <Button
                      onClick={() => onSave()}
                      disabled={
                        saving ||
                        reloading ||
                        open.conflict ||
                        !dirty ||
                        tooLarge ||
                        invalidConfig ||
                        needsWorldConfirmation([open.path])
                      }
                    >
                      {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
                      {saving ? t("saving") : t("save")}
                    </Button>
                  )}
                </div>
              )}
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
