import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, errorCode, humanizeError } from "@/lib/api";
import { useAsync, type ActionMessage } from "@/lib/hooks";
import { rebase } from "@/lib/rebase";
import type { MailSettings } from "@/lib/types";
import { EMPTY_MAIL_DRAFT, mailDraftOf, mailDraftValid, mailRequestOf, type MailDraft } from "./mail.utils";

type MailAction = "save" | "test";

export type MailSettingsForm = ReturnType<typeof useMailSettings>;

/** useMailSettings holds the outgoing mail form; onChanged runs after the stored settings change. */
export function useMailSettings(onChanged?: () => void) {
  const { t } = useTranslation("admin");
  const query = useAsync(api.getMailSettings, []);
  const [saved, setSaved] = useState<MailSettings | null>(null);
  const [draft, setDraft] = useState<MailDraft>(EMPTY_MAIL_DRAFT);
  const [busy, setBusy] = useState<MailAction | null>(null);
  const [message, setMessage] = useState<ActionMessage | null>(null);

  const adopt = useCallback((next: MailSettings) => {
    setSaved(next);
    setDraft(mailDraftOf(next));
  }, []);

  useEffect(() => {
    if (query.data) adopt(query.data);
  }, [query.data, adopt]);

  function set(update: Partial<MailDraft>) {
    setDraft((previous) => ({ ...previous, ...update }));
    setMessage(null);
  }

  /** Keeps the edits on top of the values stored now; false when those cannot be read. */
  async function takeStored(loaded: MailSettings): Promise<boolean> {
    const stored = await api.getMailSettings().catch(() => null);
    if (!stored) return false;
    setSaved(stored);
    setDraft(rebase(draft, mailDraftOf(loaded), mailDraftOf(stored)));
    return true;
  }

  async function run(action: MailAction, request: () => Promise<string>) {
    setBusy(action);
    setMessage(null);
    try {
      setMessage({ kind: "success", text: await request() });
    } catch (error) {
      const rebased = saved !== null && errorCode(error) === "mail_settings_changed" && (await takeStored(saved));
      setMessage({ kind: "error", text: rebased ? t("common:settings_rebased") : humanizeError(error) });
    } finally {
      setBusy(null);
    }
  }

  const revision = saved?.revision ?? "";

  function test() {
    return run("test", async () => {
      const { sent_to: to } = await api.testMailSettings(mailRequestOf(draft, revision));
      return t("mail_test_sent", { to });
    });
  }

  function save() {
    return run("save", async () => {
      adopt(await api.setMailSettings(mailRequestOf(draft, revision)));
      onChanged?.();
      return t("mail_saved");
    });
  }

  async function clear() {
    adopt(await api.clearMailSettings());
    onChanged?.();
    setMessage({ kind: "success", text: t("mail_cleared") });
  }

  return {
    query,
    saved,
    draft,
    set,
    busy,
    message,
    disabled: saved === null || busy !== null || query.loading,
    valid: mailDraftValid(draft, saved),
    dirty: saved !== null && JSON.stringify(draft) !== JSON.stringify(mailDraftOf(saved)),
    test,
    save,
    clear,
  };
}
