import { Languages } from "lucide-react";
import { useTranslation } from "react-i18next";
import { FormField } from "@/components/ui/form-field";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { SettingsCard } from "@/components/SettingsCard";
import { api } from "@/lib/api";
import { useSettingsDraft } from "@/lib/hooks";
import type { DefaultLanguageSettings, PanelLanguageSetting } from "@/lib/types";

// Select items cannot carry an empty value, so "follow the browser" uses a placeholder.
const FOLLOW_BROWSER = "__browser__";

const draftOf = ({ language }: DefaultLanguageSettings) => ({ language });

export function DefaultLanguageCard() {
  const { t } = useTranslation("admin");
  const form = useSettingsDraft(api.getDefaultLanguage, draftOf);

  return (
    <SettingsCard
      icon={Languages}
      title={t("default_language_title")}
      description={t("default_language_description")}
      loadingText={t("default_language_loading")}
      form={form}
      footnote={t("default_language_live")}
      saveLabel={t("default_language_save")}
      onSave={() => void form.save(({ language }, { revision }) => api.setDefaultLanguage({ language, revision }), t("default_language_saved"))}
    >
      <FormField
        id="default-language"
        label={t("default_language_label")}
        hint={t("default_language_hint")}
        className="md:max-w-sm"
      >
        <Select
          value={form.draft?.language || FOLLOW_BROWSER}
          disabled={form.disabled}
          onValueChange={(value) => form.edit({ language: value === FOLLOW_BROWSER ? "" : (value as PanelLanguageSetting) })}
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
  );
}
