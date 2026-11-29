import { useEffect, useState } from "react";
import { KeyRound } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { SettingToggleRow } from "@/components/ui/form-field";
import { Switch } from "@/components/ui/switch";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { SettingsCard } from "@/components/SettingsCard";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useAsyncAction, useRefreshSignal, useUnsavedGuard } from "@/lib/hooks";
import type { APITokenSettings } from "@/lib/types";

export function APITokenSettingsCard() {
  const { t } = useTranslation("admin");
  const query = useAsync(api.getAPITokenSettings, []);
  const reauth = useReauth();
  const [saved, setSaved] = useState<APITokenSettings | null>(null);
  const [enabled, setEnabled] = useState(false);
  const action = useAsyncAction({ ignoreError: isReauthCancelled });

  useEffect(() => {
    if (!query.data) return;
    setSaved(query.data);
    setEnabled(query.data.enabled);
  }, [query.data]);

  const dirty = saved !== null && enabled !== saved.enabled;
  useUnsavedGuard(dirty);
  useRefreshSignal(query.reload, dirty);
  const disabled = !saved || action.busy;

  async function save() {
    if (!saved || !dirty || action.busy) return;
    const next = await action.run(
      () => reauth.guard(() => api.setAPITokenSettings({ enabled, revision: saved.revision })),
      t("api_tokens_saved"),
    );
    if (!next) return;
    setSaved(next);
    setEnabled(next.enabled);
  }

  return (
    <SettingsCard
      icon={KeyRound}
      title={t("api_tokens_title")}
      badge={saved && <Badge variant={saved.enabled ? "default" : "muted"}>{t(saved.enabled ? "api_tokens_on" : "api_tokens_off")}</Badge>}
      description={t("api_tokens_description")}
      loading={query.loading}
      loadingText={t("api_tokens_loading")}
      loadError={query.error != null ? humanizeError(query.error) : null}
      dirty={dirty}
      saving={action.busy}
      saveDisabled={disabled || !dirty}
      statusText={t(dirty ? "failover_unsaved" : "failover_live")}
      discardLabel={t("platform_discard")}
      saveLabel={t("api_tokens_save")}
      message={action.message}
      contentClassName="space-y-5"
      onDiscard={() => {
        if (saved) setEnabled(saved.enabled);
        action.clear();
      }}
      onSave={() => void save()}
      extra={reauth.dialog}
    >
      <SettingToggleRow
        id="api-tokens-enabled"
        label={t("api_tokens_enabled")}
        hint={t("api_tokens_enabled_hint")}
        control={
          <Switch
            id="api-tokens-enabled"
            checked={enabled}
            disabled={disabled}
            onCheckedChange={(value) => {
              setEnabled(value);
              action.clear();
            }}
          />
        }
      />
    </SettingsCard>
  );
}
