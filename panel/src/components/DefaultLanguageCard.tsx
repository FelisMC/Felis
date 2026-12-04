import { useEffect, useState } from "react";
import { Languages } from "lucide-react";
import { useTranslation } from "react-i18next";
import { FormField } from "@/components/ui/form-field";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { SettingsCard } from "@/components/SettingsCard";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useAsyncAction, useRefreshSignal, useUnsavedGuard } from "@/lib/hooks";
import type { DefaultLanguageSettings, PanelLanguageSetting } from "@/lib/types";

// Select items cannot carry an empty value, so "follow the browser" uses a placeholder.
const FOLLOW_BROWSER = "__browser__";

export function DefaultLanguageCard() {
  const { t } = useTranslation("admin");
  const query = useAsync(api.getDefaultLanguage, []);
  const [saved, setSaved] = useState<DefaultLanguageSettings | null>(null);
  const [draft, setDraft] = useState<PanelLanguageSetting>("");
  const reauth = useReauth();
  const action = useAsyncAction({ ignoreError: isReauthCancelled });

  useEffect(() => {
    if (!query.data) return;
    setSaved(query.data);
    setDraft(query.data.language);
  }, [query.data]);

  const dirty = saved !== null && draft !== saved.language;
  useUnsavedGuard(dirty);
  useRefreshSignal(query.reload, dirty);
  const disabled = !saved || action.busy;

  async function save() {
    if (!saved || !dirty || action.busy) return;
    const next = await action.run(
      () => reauth.guard(() => api.setDefaultLanguage({ language: draft, revision: saved.revision })),
      t("default_language_saved"),
    );
    if (!next) return;
    setSaved(next);
    setDraft(next.language);
  }

  return (
    <>
      <SettingsCard
      icon={Languages}
      title={t("default_language_title")}
      description={t("default_language_description")}
      loading={query.loading}
      loadingText={t("default_language_loading")}
      loadError={query.error != null ? humanizeError(query.error) : null}
      dirty={dirty}
      saving={action.busy}
      saveDisabled={disabled || !dirty}
      statusText={t(dirty ? "platform_unsaved" : "default_language_live")}
      discardLabel={t("platform_discard")}
      saveLabel={t("default_language_save")}
      message={action.message}
      onDiscard={() => {
        if (saved) setDraft(saved.language);
        action.clear();
      }}
      onSave={() => void save()}
    >
      <FormField
        id="default-language"
        label={t("default_language_label")}
        hint={t("default_language_hint")}
        className="md:max-w-sm"
      >
        <Select
          value={draft || FOLLOW_BROWSER}
          disabled={disabled}
          onValueChange={(value) => {
            setDraft(value === FOLLOW_BROWSER ? "" : (value as PanelLanguageSetting));
            action.clear();
          }}
        >
          <SelectTrigger id="default-language">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={FOLLOW_BROWSER}>{t("default_language_browser")}</SelectItem>
            <SelectItem value="zh-CN">简体中文</SelectItem>
            <SelectItem value="en-US">English</SelectItem>
          </SelectContent>
        </Select>
      </FormField>
      </SettingsCard>
      {reauth.dialog}
    </>
  );
}
