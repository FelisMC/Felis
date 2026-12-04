import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { BINARY_EXTENSION, base64ToBytes, bytesToBase64, decodeText } from "@/components/files/encoding";
import { imageMime } from "@/components/files/imagePreview";
import { joinPath, SECRET_CONFIG_PATH } from "@/components/files/names";
import { YAML_FIELDS } from "@/components/files/yamlFields";
import { api, humanizeError } from "@/lib/api";
import { awaitExport } from "@/lib/download";
import { useUnsavedGuard } from "@/lib/hooks";
import type { ServerFileEntry } from "@/lib/types";
import { MAX_READ_BYTES, MAX_WRITE_BYTES, type FileMessage, type OpenFile } from "./serverFiles.utils";

export function useFileEditor({
  name,
  dir,
  owned,
  pending,
  accessible,
  statusError,
  changing,
  waitTitle,
  load,
  reloadWorlds,
  requireWorldConfirmation,
  onWorldJobActivity,
  setSelected,
  setMsg,
}: {
  name: string;
  dir: string;
  owned: boolean;
  pending: boolean;
  accessible: boolean;
  statusError: boolean;
  changing: boolean;
  waitTitle: string;
  load: (p: string, cached?: boolean) => Promise<void>;
  reloadWorlds: () => void;
  requireWorldConfirmation: (paths: readonly string[]) => void;
  onWorldJobActivity: () => void;
  setSelected: (path: string | null) => void;
  setMsg: (msg: FileMessage | null) => void;
}) {
  const { t } = useTranslation("files");
  const [open, setOpen] = useState<OpenFile | null>(null);
  const [opening, setOpening] = useState<string | null>(null);
  const [image, setImage] = useState<{ path: string; url: string } | null>(null);
  const previewAbort = useRef<AbortController | null>(null);
  const openingSeq = useRef(0);
  const alive = useRef(true);
  const [saving, setSaving] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [configValid, setConfigValid] = useState(true);
  const [paperGlobalOpen, setPaperGlobalOpen] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  useEffect(() => () => { ++openingSeq.current; }, []);
  useEffect(() => () => { if (image) URL.revokeObjectURL(image.url); }, [image]);
  useEffect(() => () => previewAbort.current?.abort(), []);

  const invalidConfig = !!open && (open.path === "server.properties" || !!YAML_FIELDS[open.path]) && !configValid;
  const dirty = open !== null && open.editable && open.text !== open.original;
  const dirtyBytes = open ? new TextEncoder().encode(open.text).length : 0;
  const tooLarge = dirtyBytes > MAX_WRITE_BYTES;
  useUnsavedGuard(dirty);

  function resetEditorOnServerChange() {
    setImage(null);
    previewAbort.current?.abort();
    setOpen(null);
    setPaperGlobalOpen(false);
    setOpening(null);
    ++openingSeq.current;
  }

  function requestClose() {
    if (saving || reloading) return;
    if (dirty) {
      setConfirmDiscard(true);
      return;
    }
    ++openingSeq.current;
    previewAbort.current?.abort();
    setOpening(null);
    setOpen(null);
  }

  function discardEdits() {
    setConfirmDiscard(false);
    setOpen(null);
  }

  function openCreatedFile(file: OpenFile) {
    setConfirmDiscard(false);
    setOpen(file);
  }

  async function readInto(p: string, ticket = openingSeq.current) {
    const r = await api.readServerFile(name, p);
    if (ticket !== openingSeq.current) return;
    const bytes = base64ToBytes(r.content ?? "");
    const text = decodeText(bytes);
    setConfirmDiscard(false);
    setOpen({
      path: p,
      text: text ?? "",
      original: text ?? "",
      editable: text !== null,
      sha256: r.sha256 ?? "",
      conflict: false,
      error: null,
      preview: text === null ? "binary" : undefined,
      size: bytes.length,
    });
  }

  async function openFile(entry: ServerFileEntry) {
    if (opening !== null) return;
    const p = joinPath(dir, entry.name);
    setSelected(p);
    setMsg(null);
    if (p === SECRET_CONFIG_PATH) {
      if (!owned || pending) return;
      if (!accessible || statusError || changing) {
        setMsg({ kind: "error", text: changing ? waitTitle : t("paper_global_unavailable") });
        return;
      }
      setPaperGlobalOpen(true);
      return;
    }
    if (/\.(png|jpe?g|gif|webp)$/i.test(entry.name) && entry.size <= MAX_READ_BYTES) {
      const ticket = ++openingSeq.current;
      setOpening(p);
      try {
        const tk = await api.downloadServerFile(name, p, false);
        const result = await awaitExport(tk.ticket, () => alive.current && ticket === openingSeq.current);
        if (!result) return;
        if (result.state === "failed") throw new Error(t("download_failed"));
        const controller = new AbortController();
        previewAbort.current = controller;
        const blob = await api.previewServerFile(tk.ticket, MAX_READ_BYTES, controller.signal);
        if (ticket !== openingSeq.current) return;
        const bytes = new Uint8Array(await blob.arrayBuffer());
        const mime = imageMime(bytes);
        if (!mime) throw new Error(t("image_invalid"));
        setImage({ path: p, url: URL.createObjectURL(new Blob([bytes], { type: mime })) });
        onWorldJobActivity();
      } catch (e) {
        if (ticket === openingSeq.current) setMsg({ kind: "error", text: humanizeError(e) });
      } finally {
        if (ticket === openingSeq.current) setOpening(null);
      }
      return;
    }
    let preview: "binary" | "large" | undefined;
    if (BINARY_EXTENSION.test(entry.name)) {
      preview = "binary";
    } else if (entry.size > MAX_READ_BYTES) {
      preview = "large";
    }
    if (preview) {
      setOpen({ path: p, text: "", original: "", editable: false, sha256: "", conflict: false, error: null, preview, size: entry.size });
      return;
    }
    const ticket = ++openingSeq.current;
    setOpening(p);
    setMsg(null);
    try {
      await readInto(p, ticket);
    } catch (e) {
      if (ticket === openingSeq.current) setMsg({ kind: "error", text: humanizeError(e) });
    } finally {
      if (ticket === openingSeq.current) setOpening(null);
    }
  }

  async function reloadOpen() {
    if (!open || reloading) return;
    setReloading(true);
    try {
      await readInto(open.path);
    } catch (e) {
      setOpen({ ...open, error: humanizeError(e) });
    } finally {
      setReloading(false);
    }
  }

  async function handleSave(overwrite = false) {
    if (!open?.editable || saving || reloading || (!overwrite && open.conflict) || !dirty || tooLarge || invalidConfig) return;
    setSaving(true);
    setMsg(null);
    setOpen({ ...open, error: null });
    try {
      requireWorldConfirmation([open.path]);
      await api.writeServerFile(
        name,
        open.path,
        bytesToBase64(new TextEncoder().encode(open.text)),
        overwrite ? undefined : open.sha256 || undefined,
      );
      setMsg({ kind: "success", text: t("saved", { path: open.path }) });
      setConfirmDiscard(false);
      setOpen(null);
      void load(dir);
      if (open.path === "server.properties") reloadWorlds();
    } catch (e) {
      if ((e as { code?: string }).code === "file_changed") {
        setOpen({ ...open, conflict: true, error: null });
      } else {
        setOpen({ ...open, error: humanizeError(e) });
      }
    } finally {
      setSaving(false);
    }
  }

  return {
    open,
    setOpen,
    opening,
    image,
    setImage,
    saving,
    reloading,
    setConfigValid,
    invalidConfig,
    paperGlobalOpen,
    setPaperGlobalOpen,
    confirmDiscard,
    setConfirmDiscard,
    dirty,
    dirtyBytes,
    tooLarge,
    resetEditorOnServerChange,
    requestClose,
    discardEdits,
    openCreatedFile,
    openFile,
    reloadOpen,
    handleSave,
  };
}
