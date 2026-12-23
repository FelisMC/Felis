import { ShieldAlert } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { FormField, SettingToggleRow } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { MessageLine } from "@/components/MessageLine";
import { SettingsCard } from "@/components/SettingsCard";
import { api } from "@/lib/api";
import { useSettingsDraft } from "@/lib/hooks";
import type { FailoverPolicySettings } from "@/lib/types";

interface Draft {
  automatic: boolean;
  afterMinutes: string;
  replicaMinutes: string;
}

function draftOf(p: FailoverPolicySettings): Draft {
  return { automatic: p.automatic, afterMinutes: String(p.afterMinutes), replicaMinutes: String(p.replicaMinutes) };
}

/** validDraft mirrors the server's bounds of 10–1440 minutes for failover and 15–1440 for replicas, or 0 for none. */
function validDraft(d: Draft): boolean {
  if (!/^\d+$/.test(d.afterMinutes) || !/^\d+$/.test(d.replicaMinutes)) return false;
  const after = Number(d.afterMinutes);
  const replica = Number(d.replicaMinutes);
  return after >= 10 && after <= 1440 && (replica === 0 || (replica >= 15 && replica <= 1440));
}

export function FailoverPolicyCard() {
  const { t } = useTranslation("admin");
  const form = useSettingsDraft(api.getFailoverPolicy, draftOf);
  const { saved, draft, disabled, edit } = form;
  const valid = !!draft && validDraft(draft);

  function save() {
    return form.save(
      ({ automatic, afterMinutes, replicaMinutes }, { revision }) =>
        api.setFailoverPolicy({ automatic, afterMinutes: Number(afterMinutes), replicaMinutes: Number(replicaMinutes), revision }),
      t("failover_saved"),
    );
  }

  return (
    <SettingsCard
      icon={ShieldAlert}
      title={t("failover_title")}
      badge={
        saved && (
          <Badge variant={saved.automatic ? "default" : "muted"}>
            {t(saved.automatic ? "failover_mode_automatic" : "failover_mode_manual")}
          </Badge>
        )
      }
      description={t("failover_description")}
      loadingText={t("failover_loading")}
      form={form}
      valid={valid}
      footnote={t("settings_live")}
      saveLabel={t("failover_save")}
      onSave={() => void save()}
      contentClassName="space-y-5"
    >
      <SettingToggleRow
        id="failover-auto"
        label={t("failover_auto")}
        hint={t("failover_auto_hint")}
        control={
          <Switch
            id="failover-auto"
            checked={draft?.automatic ?? false}
            disabled={disabled}
            onCheckedChange={(automatic) => edit({ automatic })}
          />
        }
      />
      <div className="grid gap-5 border-t border-border/60 pt-4 md:grid-cols-2">
        <FormField id="failover-after" label={t("failover_after")} hint={t("failover_after_hint")}>
          <Input
            id="failover-after"
            type="number"
            min={10}
            max={1440}
            step={1}
            value={draft?.afterMinutes ?? ""}
            disabled={disabled || !draft?.automatic}
            onChange={(e) => edit({ afterMinutes: e.target.value })}
          />
        </FormField>
        <FormField id="failover-replica" label={t("failover_replica")} hint={t("failover_replica_hint")}>
          <Input
            id="failover-replica"
            type="number"
            min={0}
            max={1440}
            step={1}
            value={draft?.replicaMinutes ?? ""}
            disabled={disabled}
            onChange={(e) => edit({ replicaMinutes: e.target.value })}
          />
        </FormField>
      </div>
      {draft && !valid && <MessageLine kind="error" message={t("failover_invalid")} />}
    </SettingsCard>
  );
}
