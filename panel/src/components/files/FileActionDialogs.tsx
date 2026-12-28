import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ConflictList } from "@/components/files/ConflictList";
import { conflictCount } from "@/components/files/serverFiles.utils";
import { LiveWorldDialog } from "@/components/files/LiveWorldDialog";
import { NameDialog } from "@/components/files/NameDialog";
import { nameProblem, SECRET_CONFIG_PATH, type NameProblem } from "@/components/files/names";
import { PaperGlobalConfigDialog } from "@/components/files/PaperGlobalConfigDialog";
import type { useFileWorldConfirmation } from "@/components/files/useFileWorldConfirmation";
import { touchesWorld } from "@/components/files/worldPaths";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import type { FileOp, ServerFileEntry } from "@/lib/types";
import { namingDialogTitle, taskTargets, type FileTask, type Naming } from "./serverFiles.utils";

export function FileActionDialogs({
  name,
  live,
  owned,
  accessible,
  statusError,
  changing,
  entries,
  checked,
  world,
  worldConfirmation,
  image,
  onCloseImage,
  taskDialog,
  onCloseTaskDialog,
  taskPath,
  taskTarget,
  onTaskPathChange,
  sourceURL,
  onSourceURLChange,
  onSubmitTask,
  batchDeleteOpen,
  batchDeleteWaits,
  onBatchDeleteOpenChange,
  onDeleteChecked,
  paperGlobalOpen,
  onClosePaperGlobal,
  onPaperGlobalSaved,
  naming,
  onCloseNaming,
  onCreateFile,
  onMakeFolder,
  onRenameEntry,
  deleting,
  deleteOpen,
  onDeleteOpenChange,
  onDeleteEntry,
  conflicts,
  conflictsOpen,
  onConflictsOpenChange,
  activeConflictRequest,
  onOverwriteConflicts,
}: {
  name: string;
  live: boolean;
  owned: boolean;
  accessible: boolean;
  statusError: boolean;
  changing: boolean;
  entries: ServerFileEntry[] | null;
  checked: ReadonlySet<string>;
  world: ReturnType<typeof useFileWorldConfirmation>;
  worldConfirmation: (id: string) => ReactNode;
  image: { path: string; url: string } | null;
  onCloseImage: () => void;
  taskDialog: "zip" | "url" | null;
  onCloseTaskDialog: () => void;
  taskPath: string;
  /** The file taskPath stands for; empty when it names none. */
  taskTarget: string;
  onTaskPathChange: (path: string) => void;
  sourceURL: string;
  onSourceURLChange: (url: string) => void;
  onSubmitTask: () => Promise<void>;
  batchDeleteOpen: boolean;
  /** Whether an earlier deletion still holds the stopped server. */
  batchDeleteWaits: boolean;
  onBatchDeleteOpenChange: (open: boolean) => void;
  onDeleteChecked: () => Promise<void>;
  paperGlobalOpen: boolean;
  onClosePaperGlobal: () => void;
  onPaperGlobalSaved: () => void;
  naming: Naming | null;
  onCloseNaming: () => void;
  onCreateFile: (name: string) => Promise<void>;
  onMakeFolder: (name: string) => Promise<void>;
  onRenameEntry: (name: string) => Promise<void>;
  deleting: (ServerFileEntry & { path: string }) | null;
  deleteOpen: boolean;
  onDeleteOpenChange: (open: boolean) => void;
  onDeleteEntry: () => Promise<void>;
  conflicts: FileOp | null;
  conflictsOpen: boolean;
  onConflictsOpenChange: (open: boolean) => void;
  activeConflictRequest: FileTask | null;
  onOverwriteConflicts: () => Promise<void>;
}) {
  const { t } = useTranslation("files");
  const { directories: worldDirs, needsConfirmation: needsWorldConfirmation, requireConfirmation: requireWorldConfirmation } = world;

  function problemText(p: NameProblem | null): string | null {
    return p === null ? null : t(p);
  }

  return (
    <>
      <Dialog open={image !== null} onOpenChange={(v) => { if (!v) onCloseImage(); }}>
        <DialogContent className="max-w-4xl">
          <DialogHeader>
            <DialogTitle className="break-all font-mono text-sm">{image?.path}</DialogTitle>
          </DialogHeader>
          {image && (
            <img src={image.url} alt={t("image_preview", { path: image.path })} className="mx-auto max-h-[70vh] max-w-full object-contain" />
          )}
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={taskDialog !== null}
        onOpenChange={(v) => { if (!v) onCloseTaskDialog(); }}
        title={t(taskDialog === "zip" ? "zip_selected" : "from_url")}
        confirmLabel={t(taskDialog === "zip" ? "zip_create" : "from_url_start")}
        confirmVariant="default"
        onConfirm={onSubmitTask}
        confirmDisabled={!taskTarget || (taskDialog === "url" ? !sourceURL.trim() : checked.size === 0) || needsWorldConfirmation([taskTarget])}
      >
        {taskDialog === "url" && (
          <label className="grid gap-2 text-sm">
            {t("url_label")}
            <Input
              type="url"
              value={sourceURL}
              maxLength={8192}
              onChange={(e) => onSourceURLChange(e.target.value)}
              placeholder="https://example.com/file.jar"
            />
          </label>
        )}
        {taskDialog === "url" && <p className="text-xs text-muted-foreground">{t("url_hint")}</p>}
        <label className="grid gap-2 text-sm">
          {t("target_path")}
          <Input value={taskPath} onChange={(e) => onTaskPathChange(e.target.value)} />
        </label>
        <p className="text-xs text-muted-foreground">{t(taskDialog === "url" ? "url_target_hint" : "target_path_hint")}</p>
        {taskDialog === "url" && taskTarget && (
          <p className="break-all text-xs text-muted-foreground">{t("url_saves_as", { path: taskTarget })}</p>
        )}
        {live && worldConfirmation("task-world-confirm")}
      </ConfirmDialog>

      <ConfirmDialog
        open={batchDeleteOpen}
        onOpenChange={onBatchDeleteOpenChange}
        title={t("batch_delete_title", { count: checked.size })}
        description={t("batch_delete_body")}
        confirmLabel={t("delete")}
        onConfirm={onDeleteChecked}
        confirmDisabled={checked.size === 0 || needsWorldConfirmation([...checked])}
      >
        <ul className="max-h-48 overflow-auto font-mono text-xs">
          {[...checked].map((path) => (
            <li key={path}>{path}</li>
          ))}
        </ul>
        {batchDeleteWaits && <p role="status" className="text-sm text-muted-foreground">{t("batch_delete_waits")}</p>}
        {live && worldConfirmation("batch-delete-world-confirm")}
      </ConfirmDialog>

      {paperGlobalOpen && (
        <PaperGlobalConfigDialog
          key={name}
          name={name}
          onClose={onClosePaperGlobal}
          onSaved={onPaperGlobalSaved}
          disabled={!owned || !accessible || statusError || changing}
          needsWorldConfirmation={needsWorldConfirmation([SECRET_CONFIG_PATH])}
          beforeSave={() => requireWorldConfirmation([SECRET_CONFIG_PATH])}
          worldConfirmation={
            live && (!worldDirs || touchesWorld(SECRET_CONFIG_PATH, worldDirs)) && worldConfirmation("paper-global-world-confirm")
          }
        />
      )}

      {naming && (
        <NameDialog
          open
          onOpenChange={(v) => !v && onCloseNaming()}
          title={namingDialogTitle(t, naming)}
          description={t("in_folder", { dir: naming.dir === "" ? t("root") : naming.dir })}
          label={t("name_label")}
          confirmLabel={t(naming.kind === "rename" ? "rename" : "create")}
          initial={naming.kind === "rename" ? naming.entry.name : ""}
          problem={(v) => problemText(nameProblem(v, entries, naming.kind === "rename" ? naming.entry.name : undefined))}
          onSubmit={({ file: onCreateFile, folder: onMakeFolder, rename: onRenameEntry })[naming.kind]}
        >
          {live && worldConfirmation("name-world-confirm")}
        </NameDialog>
      )}

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={onDeleteOpenChange}
        title={t(deleting?.is_dir ? "delete_folder_title" : "delete_file_title", { name: deleting?.name ?? "" })}
        description={t(deleting?.is_dir ? "delete_folder_body" : "delete_file_body")}
        confirmLabel={t("delete")}
        onConfirm={onDeleteEntry}
        confirmDisabled={deleting !== null && needsWorldConfirmation([deleting.path])}
      >
        {live && deleting && (!worldDirs || touchesWorld(deleting.path, worldDirs)) && worldConfirmation("delete-world-confirm")}
      </ConfirmDialog>

      <ConfirmDialog
        open={conflictsOpen}
        onOpenChange={onConflictsOpenChange}
        title={t(conflicts?.op === "unzip" ? "unzip_conflicts_title" : "task_conflicts_title", {
          name: conflicts?.path.split("/").pop() ?? "",
          count: conflictCount(conflicts),
        })}
        description={t(conflicts?.op === "unzip" ? "unzip_conflicts_body" : "task_conflicts_body")}
        confirmLabel={t(conflicts?.op === "unzip" ? "unzip_overwrite" : "task_overwrite")}
        onConfirm={onOverwriteConflicts}
        confirmDisabled={
          needsWorldConfirmation(activeConflictRequest ? taskTargets(activeConflictRequest) : []) ||
          (conflicts?.op !== "unzip" && !!conflicts && !activeConflictRequest)
        }
      >
        {live && worldConfirmation("unzip-world-confirm")}
        {conflicts && conflicts.op !== "unzip" && !activeConflictRequest && (
          <p className="text-sm text-muted-foreground">{t("task_retry_unavailable")}</p>
        )}
        <ConflictList op={conflicts} />
      </ConfirmDialog>

      <LiveWorldDialog world={world} />
    </>
  );
}
