import { KeyRound } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { SettingToggleRow } from "@/components/ui/form-field";
import { Switch } from "@/components/ui/switch";
import { SettingsCard } from "@/components/SettingsCard";
import { api } from "@/lib/api";
import { useSettingsDraft } from "@/lib/hooks";
import type { APITokenSettings } from "@/lib/types";

const draftOf = ({ enabled }: APITokenSettings) => ({ enabled });

export function APITokenSettingsCard() {
  const { t } = useTranslation("admin");
  const form = useSettingsDraft(api.getAPITokenSettings, draftOf);
  const { saved, draft } = form;

  return (
    <SettingsCard
      icon={KeyRound}
      title={t("api_tokens_title")}
      badge={saved && <Badge variant={saved.enabled ? "default" : "muted"}>{t(saved.enabled ? "api_tokens_on" : "api_tokens_off")}</Badge>}
      description={t("api_tokens_description")}
      loadingText={t("api_tokens_loading")}
      form={form}
      footnote={t("settings_live")}
      saveLabel={t("api_tokens_save")}
      onSave={() => void form.save(({ enabled }, { revision }) => api.setAPITokenSettings({ enabled, revision }), t("api_tokens_saved"))}
      contentClassName="space-y-5"
    >
      <SettingToggleRow
        id="api-tokens-enabled"
        label={t("api_tokens_enabled")}
        hint={t("api_tokens_enabled_hint")}
        control={
          <Switch
            id="api-tokens-enabled"
            checked={draft?.enabled ?? false}
            disabled={form.disabled}
            onCheckedChange={(enabled) => form.edit({ enabled })}
          />
        }
      />
    </SettingsCard>
  );
}
