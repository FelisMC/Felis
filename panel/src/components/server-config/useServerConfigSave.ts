import { useEffect, useRef, useState } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { api, errorCode, humanizeError } from "@/lib/api";
import type { ServerExtraPortRequest, ServerStartupSettings } from "@/lib/types";
import { uploadFile } from "@/components/files/uploadFile";
import { conflictText, type GuardedSettings } from "./conflict.utils";

type ServerPatch = Parameters<typeof api.patchServer>[1];

interface ConflictGuard {
  base: GuardedSettings;
  edited: GuardedSettings;
  /** Whether the startup settings are open and need reading again. */
  readStartup: boolean;
  onLatest: (tags: string[], extraPorts: ServerExtraPortRequest[], startup: ServerStartupSettings | null) => void;
}

/** settleConflict moves the edit onto the values stored now and says which edited settings had changed. */
async function settleConflict(serverName: string, guard: ConflictGuard, t: TFunction): Promise<string> {
  const [status, startup] = await Promise.all([
    api.status(serverName),
    guard.readStartup ? api.getStartupSettings(serverName) : null,
  ]);
  const tags = status.tags ?? [];
  const extraPorts = (status.extraPorts ?? []).map(({ protocol, port }) => ({ protocol, port }));
  guard.onLatest(tags, extraPorts, startup);
  return conflictText(guard.base, guard.edited, { ...startup, tags, extraPorts }, t);
}

function partialKey(tagsSaved: boolean, jarSaved: boolean): string | null {
  if (tagsSaved && jarSaved) return "settings_partial_both";
  if (tagsSaved) return "settings_partial_tags";
  return jarSaved ? "settings_partial_jar" : null;
}

function sendPatch(serverName: string, admin: boolean, payload: ServerPatch) {
  if (admin) return api.patchServer(serverName, payload);
  const { resources, ...rest } = payload;
  return api.patchMyServer(serverName, { ...rest, ...(resources ? { cpu: resources.cpu } : {}) });
}

export function useServerConfigSave(serverName: string) {
  const { t } = useTranslation("servers");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [uploaded, setUploaded] = useState<number | null>(null);
  const saveGeneration = useRef(0);
  const saving = useRef(false);

  useEffect(() => {
    saveGeneration.current += 1;
    saving.current = false;
    setSubmitting(false);
    setUploaded(null);
    setError(null);
    return () => {
      saveGeneration.current += 1;
    };
  }, [serverName]);

  // A started save runs to its end after the page is left; only the display then stops following it.
  async function executeSave({
    canSubmit,
    tagsChanged,
    nextTags,
    tagsBase,
    jarUpload,
    jarPath,
    admin,
    payload,
    guard,
    onCommitted,
    onDone,
    onUpdated,
  }: {
    canSubmit: boolean;
    tagsChanged: boolean;
    nextTags: string[];
    tagsBase?: string[];
    jarUpload: File | null;
    jarPath: string;
    admin: boolean;
    payload: ServerPatch;
    guard: ConflictGuard;
    onCommitted: () => void;
    onDone?: () => void;
    /** onUpdated also runs after a conflict or a failure that left part of the changes stored. */
    onUpdated: () => void;
  }) {
    if (!canSubmit || saving.current) return;
    saving.current = true;
    const ticket = ++saveGeneration.current;
    const onScreen = () => ticket === saveGeneration.current;
    let tagsSaved = false;
    let jarSaved = false;
    let outdated = false;
    setSubmitting(true);
    setError(null);
    try {
      if (tagsChanged) {
        await api.setServerTags(serverName, nextTags, tagsBase);
        tagsSaved = true;
      }
      if (jarUpload) {
        if (onScreen()) setUploaded(0);
        await uploadFile(serverName, jarPath, jarUpload, {
          overwrite: true,
          onProgress: (sent) => {
            if (onScreen()) setUploaded(sent);
          },
        });
        jarSaved = true;
      }
      if (Object.keys(payload).length > 0) await sendPatch(serverName, admin, payload);
      outdated = true;
      if (onScreen()) {
        onCommitted();
        onDone?.();
      }
    } catch (e) {
      const conflict = errorCode(e) === "conflict";
      outdated = conflict || tagsSaved || jarSaved;
      const settled = conflict && onScreen() ? await settleConflict(serverName, guard, t).catch(() => null) : null;
      const reason = settled ?? humanizeError(e);
      const partial = partialKey(tagsSaved, jarSaved);
      if (onScreen()) setError(partial ? t(partial, { path: jarPath, reason }) : reason);
    } finally {
      if (onScreen()) {
        saving.current = false;
        setSubmitting(false);
        setUploaded(null);
        if (outdated) onUpdated();
      }
    }
  }

  return {
    error,
    setError,
    submitting,
    uploaded,
    executeSave,
  };
}
