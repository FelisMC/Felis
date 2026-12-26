import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, errorCode } from "@/lib/api";
import { lobbyEulaRequired, normalizeFeaturesDraft } from "@/lib/capabilities";
import { CLOSED_FEATURES, useFeatures } from "@/lib/features";
import { useAsync, useAsyncAction } from "@/lib/hooks";
import { rebase } from "@/lib/rebase";
import type { PlatformFeaturesSettings } from "@/lib/types";

interface CommitOptions {
  syncRequireAccountLink?: boolean;
  allowSubmissions?: boolean;
}

export type FeaturesForm = ReturnType<typeof useFeaturesForm>;

function draftEquals(a: PlatformFeaturesSettings, b: PlatformFeaturesSettings): boolean {
  return (
    a.mode === b.mode &&
    a.useLobby === b.useLobby &&
    a.customImages === b.customImages &&
    a.allowSubmissions === b.allowSubmissions
  );
}

/** useFeaturesForm holds the runtime mode form; onSaved runs after the stored settings change. */
export function useFeaturesForm(onSaved?: () => void) {
  const { t } = useTranslation("admin");
  const { apply } = useFeatures();
  const query = useAsync(api.getFeatures, []);
  const { run, busy: saving, message, setMessage, clear } = useAsyncAction();
  const [saved, setSaved] = useState<PlatformFeaturesSettings | null>(null);
  const [draft, setDraft] = useState<PlatformFeaturesSettings>(CLOSED_FEATURES);
  const [lobbyEula, setLobbyEula] = useState(false);

  const adopt = useCallback((next: PlatformFeaturesSettings) => {
    setSaved(next);
    setDraft(next);
    setLobbyEula(false);
  }, []);

  useEffect(() => {
    if (query.data) adopt(query.data);
  }, [query.data, adopt]);

  const dirty = saved !== null && !draftEquals(draft, saved);
  const needsLobbyEula = lobbyEulaRequired(saved, draft);
  const busy = query.loading || saving || !saved;

  function change(update: Partial<PlatformFeaturesSettings>) {
    setDraft((previous) => normalizeFeaturesDraft({ ...previous, ...update }));
    if (update.useLobby === false) setLobbyEula(false);
    clear();
  }

  function discard() {
    if (saved) adopt(saved);
    clear();
  }

  async function commit({ syncRequireAccountLink, allowSubmissions = draft.allowSubmissions }: CommitOptions = {}) {
    if (!saved) return;
    const next = await api.setFeatures({
      mode: draft.mode,
      useLobby: saved.lobbyAvailable && draft.useLobby,
      ...(needsLobbyEula && { acceptLobbyEula: lobbyEula }),
      customImages: draft.customImages,
      allowSubmissions,
      syncRequireAccountLink,
      revision: saved.revision,
    }).catch(async (error: unknown) => {
      if (errorCode(error) !== "conflict") throw error;
      const stored = await api.getFeatures().catch(() => {
        throw error;
      });
      setSaved(stored);
      setDraft(normalizeFeaturesDraft(rebase(draft, saved, stored)));
      throw new Error(t("common:settings_rebased"));
    });
    adopt(next);
    apply(next);
    onSaved?.();
    setMessage(
      next.buildToolsDelayed
        ? { kind: "error", text: t("features_saved_tools_delayed") }
        : { kind: "success", text: t("features_saved") },
    );
  }

  return {
    query,
    saved,
    draft,
    change,
    discard,
    needsLobbyEula,
    lobbyEula,
    setLobbyEula,
    busy,
    saving,
    message,
    modeChanged: saved !== null && draft.mode !== saved.mode,
    dirty,
    canSave: dirty && !busy && (!needsLobbyEula || lobbyEula),
    commit,
    save: (options?: CommitOptions) => run(() => commit(options)),
  };
}
