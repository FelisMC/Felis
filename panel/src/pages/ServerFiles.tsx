import { useEffect, useState } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { Info, Snowflake, Square, Upload } from "lucide-react";
import { useTranslation } from "react-i18next";
import { FileActionDialogs } from "@/components/files/FileActionDialogs";
import { FileBrowserToolbar } from "@/components/files/FileBrowserToolbar";
import { FileEditorDialog } from "@/components/files/FileEditorDialog";
import { FileOps } from "@/components/files/FileOps";
import { FileTable } from "@/components/files/FileTable";
import { joinPath, SECRET_CONFIG_PATH } from "@/components/files/names";
import type { FileMessage } from "@/components/files/serverFiles.utils";
import { UploadQueue } from "@/components/files/UploadQueue";
import { useDirectoryListing } from "@/components/files/useDirectoryListing";
import { useFileActions } from "@/components/files/useFileActions";
import { useFileDialogs } from "@/components/files/useFileDialogs";
import { useFileEditor } from "@/components/files/useFileEditor";
import { useFileWorldConfirmation } from "@/components/files/useFileWorldConfirmation";
import { startFailure } from "@/components/phase.utils";
import { PowerButton } from "@/components/PowerButton";
import { DiskUsage } from "@/components/ResourceUsage";
import { ErrorState, Loading, NotYours } from "@/components/States";
import { TabHeader } from "@/components/TabHeader";
import { MessageLine } from "@/components/MessageLine";
import { Card, CardContent } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { api, humanizeError } from "@/lib/api";
import { STATUS_POLL_FAST_MS, useAsync, usePolling } from "@/lib/hooks";
import { canManageRole, loginOwnerOnly, ownershipPending, resolveServerAccessRole } from "@/lib/ownership";
import { useTier } from "@/lib/tier";
import { cn } from "@/lib/utils";

export function ServerFiles() {
  const { name = "" } = useParams();
  const [params] = useSearchParams();
  const { t, i18n } = useTranslation("files");
  const locale = i18n.language;
  const { isAdmin, isOwner, loading: tierLoading } = useTier();
  const readOnly = loginOwnerOnly(name, isOwner);

  const statusQ = useAsync(() => api.status(name), [name]);
  const mineQ = useAsync(() => (isAdmin ? Promise.resolve([]) : api.myServers()), [isAdmin, name]);
  const pending = ownershipPending(tierLoading, isAdmin, mineQ.data, mineQ.error);
  const owned = statusQ.data ? canManageRole(resolveServerAccessRole(isAdmin, statusQ.data, mineQ.data, name)) : false;
  const stopped = statusQ.data?.phase === "Stopped";
  const live = statusQ.data?.phase === "Running" && statusQ.data.desiredState === "Running";
  const accessible = stopped || live;
  const hibernated = statusQ.data?.desiredState === "Hibernated";

  const world = useFileWorldConfirmation(name, owned, live);
  const { confirmed: worldConfirmed, setConfirmed: setWorldConfirmed,
    requireConfirmation: requireWorldConfirmation, reload: reloadWorlds } = world;

  function worldConfirmation(id: string) {
    return (
      <label htmlFor={id} className="flex items-start gap-2 text-sm">
        <Checkbox id={id} checked={worldConfirmed} onChange={(e) => setWorldConfirmed(e.target.checked)} />
        <span>{t("live_world_confirm")}</span>
      </label>
    );
  }

  const [selected, setSelected] = useState<string | null>(null);
  const [checked, setChecked] = useState<ReadonlySet<string>>(new Set());
  const [menuPath, setMenuPath] = useState<string | null>(null);
  const [msg, setMsg] = useState<FileMessage | null>(null);
  const [dragDepth, setDragDepth] = useState(0);

  const listing = useDirectoryListing({
    name,
    initialDir: params.get("path") ?? "",
    owned,
    accessible,
    setChecked,
    setMenuPath,
    setMsg,
  });
  usePolling(statusQ.reload, STATUS_POLL_FAST_MS);

  const actions = useFileActions({
    name,
    dir: listing.dir,
    owned,
    accessible,
    entries: listing.entries,
    free: listing.free,
    checked,
    setChecked,
    setMsg,
    load: listing.load,
    world,
    clearFolderCache: listing.clearFolderCache,
  });

  const editor = useFileEditor({
    name,
    dir: listing.dir,
    owned,
    readOnly,
    pending,
    accessible,
    statusError: !!statusQ.error,
    changing: actions.changing,
    waitTitle: actions.waitTitle,
    load: listing.load,
    reloadWorlds,
    requireWorldConfirmation,
    setSelected,
    setMsg,
  });

  const dialogs = useFileDialogs({
    name,
    dir: listing.dir,
    checked,
    requireWorldConfirmation,
    reloadWorlds,
    load: listing.load,
    runTask: actions.runTask,
    openCreatedFile: editor.openCreatedFile,
    setMsg,
  });

  const { resetActionsOnServerChange } = actions;
  const { resetEditorOnServerChange } = editor;
  useEffect(() => {
    resetActionsOnServerChange();
    resetEditorOnServerChange();
    setChecked(new Set());
    setMenuPath(null);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- Reset only when switching servers; hook reset callbacks are intentionally excluded.
  }, [name]);

  const draggingFiles = (e: React.DragEvent) => !readOnly && Array.from(e.dataTransfer.types).includes("Files");

  function selectAll(value: boolean) {
    const entries = listing.entries ?? [];
    setChecked(new Set(value ? entries.slice(0, 500).map((entry) => joinPath(listing.dir, entry.name)) : []));
    if (value && entries.length > 500) setMsg({ kind: "error", text: t("selection_limit") });
  }

  if (statusQ.loading && !statusQ.data) return <Loading />;
  if (statusQ.error && !statusQ.data) return <ErrorState error={statusQ.error} onRetry={statusQ.reload} />;
  if (!statusQ.data) return null;
  const statusData = statusQ.data;
  const header = <TabHeader description={t("servers:files_link_desc")} />;
  const diskCard = (
    <div className="space-y-2">
      <DiskUsage disk={statusQ.error && statusData.disk ? { ...statusData.disk, stale: true } : statusData.disk} diskFull={statusData.diskFull} />
      {statusData.diskFull && <p className="text-xs text-muted-foreground">{t("disk_cleanup_hint")}</p>}
    </div>
  );

  function renderAccessibleFiles() {
    if (!accessible) {
      return (
        <Card>
          <CardContent className="flex flex-col items-center gap-3 py-14 text-center">
            {hibernated ? <Snowflake className="h-7 w-7 text-muted-foreground/70" /> : <Square className="h-7 w-7 text-muted-foreground/70" />}
            <div>
              <p className="font-medium">{t(hibernated ? "hibernated_files_title" : "stopped_required_title")}</p>
              <p className="mx-auto mt-1 max-w-md text-sm text-muted-foreground">
                {t(hibernated ? "hibernated_files_body" : "stopped_required_body")}
              </p>
            </div>
            <PowerButton
              name={name}
              phase={statusData.phase}
              desiredState={statusData.desiredState}
              failed={startFailure(statusData) !== null}
              playersOnline={statusData.playersOnline}
              playerCountUnknown={statusData.playerCountUnknown}
              retiring={statusData.retiring}
              diskFull={statusData.diskFull}
              stopOnly={!hibernated}
              onChanged={statusQ.reload}
              className="items-center"
            />
          </CardContent>
        </Card>
      );
    }
    if (listing.listLoading && listing.entries === null) return <Loading />;
    if (listing.listErr) return <ErrorState error={listing.listErr} onRetry={() => { void listing.load(listing.dir); reloadWorlds(); }} />;
    return (
      <Card
        className="relative overflow-hidden"
        onDragEnter={(e) => { if (draggingFiles(e)) { e.preventDefault(); setDragDepth((d) => d + 1); } }}
        onDragOver={(e) => { if (draggingFiles(e)) { e.preventDefault(); e.dataTransfer.dropEffect = "copy"; } }}
        onDragLeave={(e) => { if (draggingFiles(e)) setDragDepth((d) => Math.max(0, d - 1)); }}
        onDrop={(e) => { if (draggingFiles(e)) { e.preventDefault(); setDragDepth(0); void actions.addDropped(e.dataTransfer); } }}
      >
        {dragDepth > 0 && (
          <div
            className={cn(
              "pointer-events-none absolute inset-0 z-10 flex flex-col items-center justify-center gap-2",
              "rounded-lg border-2 border-dashed border-primary bg-background/85 text-center backdrop-blur-[1px]",
            )}
          >
            <Upload className="h-7 w-7 text-primary" />
            <p className="px-4 text-sm font-medium">{t("drop_here", { dir: listing.dir === "" ? t("root") : listing.dir })}</p>
          </div>
        )}
        <CardContent className="p-0">
          <FileBrowserToolbar
            name={name}
            dir={listing.dir}
            readOnly={readOnly}
            segments={listing.dir === "" ? [] : listing.dir.split("/")}
            listLoading={listing.listLoading}
            listTarget={listing.listTarget}
            held={actions.held}
            changing={actions.changing}
            waitTitle={actions.waitTitle}
            query={listing.query}
            onQueryChange={listing.setQuery}
            searching={listing.searching}
            searchActive={listing.searchActive}
            onSearch={(e) => { e.preventDefault(); void listing.searchFiles(); }}
            onLoadDir={(p, c) => void listing.load(p, c)}
            onAddFiles={actions.addFiles}
            clipboard={actions.clipboard}
            onBeginTask={actions.beginTask}
            checked={checked}
            onCopyPaths={actions.copyPaths}
            onDownloadSelected={() => void actions.download()}
            onOpenZipDialog={() => { dialogs.setTaskPath(joinPath(listing.dir, "archive.zip")); dialogs.setTaskDialog("zip"); }}
            onOpenBatchDelete={() => dialogs.setBatchDeleteOpen(true)}
            onAskNaming={dialogs.ask}
            onOpenUrlDialog={() => { dialogs.setTaskPath(joinPath(listing.dir, "")); dialogs.setSourceURL(""); dialogs.setTaskDialog("url"); }}
            onRefresh={() => { void listing.load(listing.dir); actions.fileOps.refresh(); reloadWorlds(); }}
          />
          <FileOps ops={actions.fileOps.ops} error={actions.fileOps.error} onDismiss={actions.fileOps.dismiss} onConflicts={actions.showConflicts} />
          <UploadQueue uploads={actions.uploads} dir={listing.dir} />
          <FileTable
            dir={listing.dir}
            readOnly={readOnly}
            entries={listing.entries}
            truncated={listing.truncated}
            searchActive={listing.searchActive}
            now={Date.now()}
            locale={locale}
            selected={selected}
            onSelect={setSelected}
            checked={checked}
            onCheckedChange={setChecked}
            onSelectAll={selectAll}
            menuPath={menuPath}
            onMenuPathChange={setMenuPath}
            opening={editor.opening}
            listLoading={listing.listLoading}
            listTarget={listing.listTarget}
            changing={actions.changing}
            waitTitle={actions.waitTitle}
            downloading={actions.downloading}
            unzipping={actions.unzipping}
            onLoadDir={(p, c) => void listing.load(p, c)}
            onOpenFile={(e) => void editor.openFile(e)}
            onStartUnzip={(e) => void actions.startUnzip(e)}
            onDownload={(e) => void actions.download(e)}
            onAskNaming={dialogs.ask}
            onRequestDelete={(e) => { dialogs.setDeleting(e); dialogs.setDeleteOpen(true); }}
            onCopyPaths={actions.copyPaths}
            onSetMsg={setMsg}
          />
        </CardContent>
      </Card>
    );
  }

  function renderFilesPageContent() {
    if (pending) return <Loading />;
    if (mineQ.error) return <ErrorState error={mineQ.error} onRetry={mineQ.reload} />;
    if (!owned) return <NotYours title={t("not_yours_title")} body={t("not_yours_body")} />;
    return (
      <div className="space-y-4">
        {statusData.diskFull && diskCard}
        {readOnly && (
          <p role="status" className="flex items-start gap-2 text-xs text-muted-foreground">
            <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            {t("login_owner_only")}
          </p>
        )}
        {live && !readOnly && (
          <p role="status" className="flex items-start gap-2 text-xs text-muted-foreground">
            <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            {t("live_warning")}
          </p>
        )}
        {msg && <MessageLine kind={msg.kind} message={msg.text} />}
        {statusQ.error != null && (
          <MessageLine kind="error" message={t("status_refresh_failed", { reason: humanizeError(statusQ.error) })} />
        )}
        {renderAccessibleFiles()}
        {!statusData.diskFull && diskCard}
      </div>
    );
  }

  return (
    <>
      {header}
      {renderFilesPageContent()}
      <FileEditorDialog
        name={name}
        dir={listing.dir}
        readOnly={readOnly}
        open={editor.open}
        opening={editor.opening}
        live={live}
        worldDirs={world.directories}
        saving={editor.saving}
        reloading={editor.reloading}
        dirty={editor.dirty}
        dirtyBytes={editor.dirtyBytes}
        tooLarge={editor.tooLarge}
        invalidConfig={editor.invalidConfig}
        changing={actions.changing}
        downloading={actions.downloading}
        confirmDiscard={editor.confirmDiscard}
        msg={msg}
        needsWorldConfirmation={world.needsConfirmation}
        worldConfirmation={worldConfirmation}
        onRequestClose={editor.requestClose}
        onDiscardEdits={editor.discardEdits}
        onCancelDiscard={() => editor.setConfirmDiscard(false)}
        onTextChange={(text) => editor.open && editor.setOpen({ ...editor.open, text })}
        onSave={(overwrite) => void editor.handleSave(overwrite)}
        onReloadOpen={() => void editor.reloadOpen()}
        onValidityChange={editor.setConfigValid}
        onDownload={(entry) => void actions.download(entry)}
      />
      <FileActionDialogs
        name={name}
        dir={listing.dir}
        live={live}
        pending={pending}
        owned={owned}
        accessible={accessible}
        statusError={!!statusQ.error}
        changing={actions.changing}
        entries={listing.entries}
        checked={checked}
        world={world}
        worldConfirmation={worldConfirmation}
        image={editor.image}
        onCloseImage={() => editor.setImage(null)}
        taskDialog={dialogs.taskDialog}
        onCloseTaskDialog={() => dialogs.setTaskDialog(null)}
        taskPath={dialogs.taskPath}
        onTaskPathChange={dialogs.setTaskPath}
        sourceURL={dialogs.sourceURL}
        onSourceURLChange={dialogs.setSourceURL}
        onSubmitTask={dialogs.submitTask}
        batchDeleteOpen={dialogs.batchDeleteOpen}
        onBatchDeleteOpenChange={dialogs.setBatchDeleteOpen}
        onDeleteChecked={actions.deleteChecked}
        paperGlobalOpen={editor.paperGlobalOpen}
        onClosePaperGlobal={() => editor.setPaperGlobalOpen(false)}
        onPaperGlobalSaved={() => {
          editor.setPaperGlobalOpen(false);
          setMsg({ kind: "success", text: t("saved", { path: SECRET_CONFIG_PATH }) });
          void listing.load(listing.dir);
        }}
        naming={dialogs.naming}
        onCloseNaming={() => dialogs.setNaming(null)}
        onCreateFile={dialogs.createFile}
        onMakeFolder={dialogs.makeFolder}
        onRenameEntry={dialogs.renameEntry}
        deleting={dialogs.deleting}
        deleteOpen={dialogs.deleteOpen}
        onDeleteOpenChange={dialogs.setDeleteOpen}
        onDeleteEntry={dialogs.deleteEntry}
        conflicts={actions.conflicts}
        conflictsOpen={actions.conflictsOpen}
        onConflictsOpenChange={actions.setConflictsOpen}
        activeConflictRequest={actions.activeConflictRequest}
        onOverwriteConflicts={actions.overwriteConflicts}
      />
    </>
  );
}
