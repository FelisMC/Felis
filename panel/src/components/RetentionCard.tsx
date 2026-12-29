import { useState } from "react";
import { Archive, RotateCcw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { SettingsCard } from "@/components/SettingsCard";
import { api, errorCode } from "@/lib/api";
import { useSettingsDraft } from "@/lib/hooks";
import { cn } from "@/lib/utils";
import {
  invalidRetentionKeys,
  RETENTION_BOUNDS,
  retentionDraft,
  type RetentionKey,
  retentionPolicy,
} from "@/components/retention.utils";

const GROUPS: { title: string; keys: RetentionKey[] }[] = [
  { title: "retention_group_manual", keys: ["manualKeep", "manualRetentionDays", "manualCooldownMinutes"] },
  { title: "retention_group_scheduled", keys: ["scheduledEveryHours", "scheduledKeep", "taskKeep", "scheduledRetentionDays"] },
  { title: "retention_group_store", keys: ["releasedRetentionDays", "maxStoreGiB", "auditRetentionDays"] },
];

// Panel retention overrides TOML; clearing restores file settings.
export function RetentionCard() {
  const { t } = useTranslation("admin");
  const form = useSettingsDraft(api.getArchivePolicy, retentionDraft);
  const { saved, draft, disabled, dirty } = form;
  const [confirmClear, setConfirmClear] = useState(false);
  const invalid = draft ? invalidRetentionKeys(draft) : [];
  const unreadable = errorCode(form.query.error) === "archive_policy_unreadable";

  async function clear() {
    form.replace(await api.clearArchivePolicy(), t("retention_cleared"));
    if (unreadable) form.query.reload();
  }

  function save() {
    return form.save((d, { revision }) => api.setArchivePolicy({ ...retentionPolicy(d), revision }), t("retention_saved"));
  }

  return (
    <>
      <SettingsCard
        icon={Archive}
        title={t("retention_title")}
        badge={saved && <Badge variant={saved.source === "panel" ? "default" : "muted"}>{t(`retention_source_${saved.source}`)}</Badge>}
        description={t("retention_description")}
        loadingText={t("retention_loading")}
        form={form}
        valid={invalid.length === 0}
        footnote={t("retention_live")}
        saveLabel={t("retention_save")}
        onSave={() => void save()}
        action={
          (unreadable || (saved?.source === "panel" && !dirty)) && (
            <Button variant="outline" disabled={unreadable ? form.busy : disabled} onClick={() => setConfirmClear(true)}>
              <RotateCcw />
              {t("retention_clear")}
            </Button>
          )
        }
        contentClassName="space-y-6"
      >
        {GROUPS.map((group) => (
          <fieldset key={group.title} className="space-y-3 border-t border-border/60 pt-4 first-of-type:border-t-0 first-of-type:pt-0">
            <legend className="text-sm font-medium">{t(group.title)}</legend>
            <div className={cn("grid gap-5", group.keys.length > 3 ? "md:grid-cols-2 xl:grid-cols-4" : "md:grid-cols-3")}>
              {group.keys.map((key) => {
                const { min, max, allowZero } = RETENTION_BOUNDS[key];
                const bad = invalid.includes(key);
                return (
                  <div key={key} className="space-y-2">
                    <Label htmlFor={`retention-${key}`}>{t(`retention_${key}`)}</Label>
                    <Input
                      id={`retention-${key}`}
                      type="number"
                      min={allowZero ? 0 : min}
                      max={max}
                      step={1}
                      value={draft?.[key] ?? ""}
                      disabled={disabled}
                      aria-invalid={bad}
                      onChange={(e) => form.edit({ [key]: e.target.value })}
                    />
                    <p className={cn("text-xs leading-relaxed", bad ? "text-destructive" : "text-muted-foreground")}>
                      {t(`retention_${key}_hint`)}
                    </p>
                  </div>
                );
              })}
            </div>
          </fieldset>
        ))}
      </SettingsCard>
      <ConfirmDialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title={t("retention_clear")}
        description={t("retention_clear_confirm")}
        confirmLabel={t("retention_clear")}
        onConfirm={clear}
      />
    </>
  );
}
