import { MoonStar } from "lucide-react";
import { useTranslation } from "react-i18next";
import { SettingsCard } from "@/components/SettingsCard";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";
import { useSettingsDraft } from "@/lib/hooks";
import type { WakePolicySettings } from "@/lib/types";

const MAX_RUNNING_SERVERS = 10_000;
const MAX_COOLDOWN_SECONDS = 3_600;

const draftOf = (policy: WakePolicySettings) => ({
  limit: String(policy.maxRunningServers),
  cooldown: String(policy.wakeCooldownSeconds),
});

const wholeUpTo = (typed: string, max: number) => /^\d+$/.test(typed) && Number(typed) <= max;

export function WakePolicyCard() {
  const { t } = useTranslation("admin");
  const form = useSettingsDraft(api.getWakePolicy, draftOf);
  const { draft, disabled, edit } = form;

  function save() {
    return form.save(
      ({ limit, cooldown }, { revision }) =>
        api.setWakePolicy({ maxRunningServers: Number(limit), wakeCooldownSeconds: Number(cooldown), revision }),
      t("platform_saved"),
    );
  }

  return (
    <SettingsCard
      icon={MoonStar}
      title={t("platform_wake_title")}
      description={t("platform_scope")}
      loadingText={t("platform_loading")}
      form={form}
      valid={!!draft && wholeUpTo(draft.limit, MAX_RUNNING_SERVERS) && wholeUpTo(draft.cooldown, MAX_COOLDOWN_SECONDS)}
      footnote={t("platform_live")}
      saveLabel={t("platform_save")}
      onSave={() => void save()}
      contentClassName="space-y-6"
    >
      <div className="grid gap-6 md:grid-cols-2">
        <FormField id="running-limit" label={t("platform_limit")} hint={t("platform_limit_hint")}>
          <Input
            id="running-limit"
            type="number"
            min={0}
            max={MAX_RUNNING_SERVERS}
            step={1}
            value={draft?.limit ?? ""}
            disabled={disabled}
            onChange={(e) => edit({ limit: e.target.value })}
          />
        </FormField>
        <FormField id="wake-cooldown" label={t("platform_cooldown")} hint={t("platform_cooldown_hint")}>
          <Input
            id="wake-cooldown"
            type="number"
            min={0}
            max={MAX_COOLDOWN_SECONDS}
            step={1}
            value={draft?.cooldown ?? ""}
            disabled={disabled}
            onChange={(e) => edit({ cooldown: e.target.value })}
          />
        </FormField>
      </div>
    </SettingsCard>
  );
}
