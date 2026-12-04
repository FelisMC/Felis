import { useEffect, useRef, useState } from "react";
import { api, humanizeError } from "@/lib/api";
import { uploadFile } from "@/components/files/uploadFile";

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
    return () => {
      saveGeneration.current += 1;
    };
  }, [serverName]);

  async function executeSave({
    canSubmit,
    tagsChanged,
    nextTags,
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
    jarUpload: File | null;
    jarPath: string;
    admin: boolean;
    payload: Parameters<typeof api.patchServer>[1];
    onCommitted: () => void;
    onDone?: () => void;
    onUpdated: () => void;
  }) {
    if (!canSubmit || saving.current) return;
    saving.current = true;
    const ticket = ++saveGeneration.current;
    setSubmitting(true);
    setError(null);
    try {
      if (tagsChanged) {
        await api.setServerTags(serverName, nextTags);
        if (ticket !== saveGeneration.current) return;
      }
      if (jarUpload) {
        setUploaded(0);
        await uploadFile(serverName, jarPath, jarUpload, {
          overwrite: true,
          onProgress: (sent) => {
            if (ticket === saveGeneration.current) setUploaded(sent);
          },
        });
        if (ticket !== saveGeneration.current) return;
      }
      if (Object.keys(payload).length > 0) {
        if (admin) {
          await api.patchServer(serverName, payload);
        } else {
          const { resources, ...rest } = payload;
          await api.patchMyServer(serverName, { ...rest, ...(resources ? { cpu: resources.cpu } : {}) });
        }
      }
      if (ticket !== saveGeneration.current) return;
      onCommitted();
      onDone?.();
      onUpdated();
    } catch (e) {
      if (ticket === saveGeneration.current) setError(humanizeError(e));
    } finally {
      if (ticket === saveGeneration.current) {
        saving.current = false;
        setSubmitting(false);
        setUploaded(null);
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
