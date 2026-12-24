import { useEffect } from "react";
import { Loader2, Save, Shield, Users } from "lucide-react";
import { useTranslation } from "react-i18next";
import { MessageLine } from "@/components/MessageLine";
import { FeatureToggles } from "@/components/platform-mode/FeatureToggles";
import { useFeaturesForm } from "@/components/platform-mode/useFeaturesForm";
import { Button } from "@/components/ui/button";
import { humanizeError } from "@/lib/api";
import { SetupOptionCard } from "./SetupOptionCard";
import type { ReportDirty } from "./useStepLeave";

const MODES = [
  { value: "team", icon: Shield },
  { value: "community", icon: Users },
] as const;

export function SetupModeForm({ onDirty }: { onDirty: ReportDirty }) {
  const { t } = useTranslation(["auth", "admin"]);
  const form = useFeaturesForm();
  const { query, draft, change, busy, saving, message, canSave, modeChanged, dirty, save } = form;

  useEffect(() => {
    onDirty("mode", dirty);
  }, [onDirty, dirty]);

  return (
    <div className="space-y-5">
      {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
      <div role="radiogroup" aria-label={t("admin:features_title")} className="grid gap-3 md:grid-cols-2">
        {MODES.map(({ value, icon }) => (
          <SetupOptionCard
            key={value}
            active={draft.mode === value}
            icon={icon}
            title={t(`admin:features_mode_${value}`)}
            description={t(`admin:features_mode_${value}_hint`)}
            disabled={busy}
            onSelect={() => change({ mode: value })}
          />
        ))}
      </div>

      <section className="space-y-2.5 border-t border-border/70 pt-3.5">
        <h3 className="text-sm font-medium text-foreground">{t("auth:setup_mode_components_section")}</h3>
        <FeatureToggles idPrefix="setup-features" form={form} />
      </section>

      {message && <MessageLine kind={message.kind} message={message.text} />}

      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-4">
        <p className="text-xs text-muted-foreground">{t("auth:setup_mode_policy_note")}</p>
        <Button
          size="sm"
          disabled={!canSave}
          onClick={() => void save({
            syncRequireAccountLink: modeChanged,
            allowSubmissions: draft.mode === "community" && draft.allowSubmissions,
          })}
        >
          {saving ? <Loader2 className="animate-spin" /> : <Save />}
          {t("admin:features_save")}
        </Button>
      </div>
    </div>
  );
}
