import { useState } from "react";
import { useTranslation } from "react-i18next";
import { joinPath, topPaths } from "@/components/files/names";
import { api } from "@/lib/api";
import type { ActionMessage } from "@/lib/hooks";
import type { ServerFileEntry } from "@/lib/types";
import { urlTargetPath, zipTargetPath, type FileTask, type Naming, type OpenFile } from "./serverFiles.utils";

export function useFileDialogs({
  name,
  checked,
  requireWorldConfirmation,
  reloadWorlds,
  load,
  refresh,
  runTask,
  refreshOps,
  openCreatedFile,
  setMsg,
}: {
  name: string;
  checked: ReadonlySet<string>;
  requireWorldConfirmation: (paths: readonly string[]) => void;
  reloadWorlds: () => void;
  load: (p: string, cached?: boolean) => Promise<void>;
  refresh: () => void;
  runTask: (request: FileTask, overwrite?: boolean) => Promise<void>;
  refreshOps: () => void;
  openCreatedFile: (file: OpenFile) => void;
  setMsg: (msg: ActionMessage | null) => void;
}) {
  const { t } = useTranslation("files");
  const [naming, setNaming] = useState<Naming | null>(null);
  const [deleting, setDeleting] = useState<(ServerFileEntry & { path: string }) | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [taskDialog, setTaskDialog] = useState<"zip" | "url" | null>(null);
  const [taskPath, setTaskPath] = useState("");
  const [sourceURL, setSourceURL] = useState("");
  const [batchDeleteOpen, setBatchDeleteOpen] = useState(false);
  const taskTarget = taskDialog === "url" ? urlTargetPath(taskPath, sourceURL) : zipTargetPath(taskPath);

  function ask(next: Naming) {
    setMsg(null);
    setNaming(next);
  }

  async function createFile(n: string) {
    if (!naming) return;
    const p = joinPath(naming.dir, n);
    requireWorldConfirmation([p]);
    const r = await api.createServerFile(name, p, "");
    if (p === "server.properties") reloadWorlds();
    openCreatedFile({
      path: p,
      text: "",
      original: "",
      editable: true,
      sha256: r.sha256 ?? "",
      conflict: false,
      error: null,
    });
    void load(naming.dir);
  }

  async function makeFolder(n: string) {
    if (!naming) return;
    const p = joinPath(naming.dir, n);
    requireWorldConfirmation([p]);
    await api.mkdirServerFolder(name, p);
    setMsg({ kind: "success", text: t("folder_created", { path: p }) });
    void load(naming.dir);
  }

  async function renameEntry(n: string) {
    if (naming?.kind !== "rename") return;
    requireWorldConfirmation([joinPath(naming.dir, naming.entry.name), joinPath(naming.dir, n)]);
    await api.renameServerFile(name, joinPath(naming.dir, naming.entry.name), joinPath(naming.dir, n));
    setMsg({ kind: "success", text: t("renamed", { from: naming.entry.name, to: n }) });
    refresh();
  }

  async function deleteEntry() {
    if (!deleting) return;
    const p = deleting.path;
    requireWorldConfirmation([p]);
    try {
      await api.deleteServerFile(name, p);
    } finally {
      refreshOps();
    }
    if (p === "server.properties") reloadWorlds();
    setMsg({ kind: "success", text: t("deleted", { path: p }) });
    refresh();
  }

  async function submitTask() {
    if (!taskTarget) throw new Error(t("name_required"));
    await runTask(
      taskDialog === "zip"
        ? { kind: "zip", paths: topPaths([...checked]), to: taskTarget }
        : { kind: "url", url: sourceURL.trim(), path: taskTarget },
    );
  }

  return {
    naming,
    setNaming,
    deleting,
    setDeleting,
    deleteOpen,
    setDeleteOpen,
    taskDialog,
    setTaskDialog,
    taskPath,
    setTaskPath,
    taskTarget,
    sourceURL,
    setSourceURL,
    batchDeleteOpen,
    setBatchDeleteOpen,
    ask,
    createFile,
    makeFolder,
    renameEntry,
    deleteEntry,
    submitTask,
  };
}
