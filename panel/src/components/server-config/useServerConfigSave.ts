import { useEffect, useRef, useState } from "react";
import { api, humanizeError } from "@/lib/api";
import { uploadFile } from "@/components/files/uploadFile";

type ServerPatch = Parameters<typeof api.patchServer>[1];

function sendPatch(serverName: string, admin: boolean, payload: ServerPatch) {
  if (admin) return api.patchServer(serverName, payload);
  const { resources, ...rest } = payload;
  return api.patchMyServer(serverName, { ...rest, ...(resources ? { cpu: resources.cpu } : {}) });
}

export function useServerConfigSave(serverName: string) {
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
    onCommitted: () => void;
    onDone?: () => void;
    /** onUpdated also runs after a failure that left part of the changes stored. */
    onUpdated: () => void;
  }) {
    if (!canSubmit || saving.current) return;
    saving.current = true;
    const ticket = ++saveGeneration.current;
    const onScreen = () => ticket === saveGeneration.current;
    let stored = false;
    setSubmitting(true);
    setError(null);
    try {
      if (tagsChanged) {
        await api.setServerTags(serverName, nextTags, tagsBase);
        stored = true;
      }
      if (jarUpload) {
        if (onScreen()) setUploaded(0);
        await uploadFile(serverName, jarPath, jarUpload, {
          overwrite: true,
          onProgress: (sent) => {
            if (onScreen()) setUploaded(sent);
          },
        });
        stored = true;
      }
      if (Object.keys(payload).length > 0) {
        await sendPatch(serverName, admin, payload);
        stored = true;
      }
      if (onScreen()) {
        onCommitted();
        onDone?.();
      }
    } catch (e) {
      if (onScreen()) setError(humanizeError(e));
    } finally {
      if (onScreen()) {
        saving.current = false;
        setSubmitting(false);
        setUploaded(null);
        if (stored) onUpdated();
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
