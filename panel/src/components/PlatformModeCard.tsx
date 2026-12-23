import { useState } from "react";
import type { LucideIcon } from "lucide-react";
import { Loader2, Save, SlidersHorizontal, Users, Shield } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { FeatureToggles } from "@/components/platform-mode/FeatureToggles";
import { useFeaturesForm } from "@/components/platform-mode/useFeaturesForm";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { humanizeError } from "@/lib/api";
import { useRefreshSignal, useUnsavedGuard } from "@/lib/hooks";
import type { PlatformMode } from "@/lib/types";
import { cn } from "@/lib/utils";

const MODES: { value: PlatformMode; icon: LucideIcon }[] = [
  { value: "team", icon: Shield },
  { value: "community", icon: Users },
];

function SyncOption({ label, hint, checked, onChange }: {
  label: string;
  hint: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <label className="flex cursor-pointer items-start gap-2.5">
      <Checkbox className="mt-0.5" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      <span>
        <span className="block font-medium text-foreground">{label}</span>
        <span className="block text-xs text-muted-foreground">{hint}</span>
      </span>
    </label>
  );
}

export function PlatformModeCard({ onApplied }: { onApplied?: () => void }) {
  const { t } = useTranslation("admin");
  const form = useFeaturesForm(onApplied);
  const { query, draft, change, discard, dirty, busy, saving, message, canSave, modeChanged, commit, save } = form;
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [syncLink, setSyncLink] = useState(true);
  const [syncSubmissions, setSyncSubmissions] = useState(true);
  useUnsavedGuard(dirty);
  useRefreshSignal(query.reload, dirty);

  function requestSave() {
    if (!modeChanged) {
      void save();
      return;
    }
    setSyncLink(true);
    setSyncSubmissions(true);
    setConfirmOpen(true);
  }

  function switchMode() {
    return commit({
      syncRequireAccountLink: syncLink,
      allowSubmissions: draft.customImages && syncSubmissions ? draft.mode === "community" : draft.allowSubmissions,
    });
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <SlidersHorizontal className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("features_title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4" aria-busy={query.loading}>
        {query.loading && (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("features_loading")}
          </p>
        )}

        <div className="grid gap-3 sm:grid-cols-2" role="group" aria-label={t("features_mode_label")}>
          {MODES.map(({ value, icon: Icon }) => {
            const active = draft.mode === value;
            return (
              <button
                key={value}
                type="button"
                aria-pressed={active}
                disabled={busy}
                onClick={() => change({ mode: value })}
                className={cn(
                  "flex flex-col items-start gap-1 rounded-lg border px-3.5 py-2.5 text-left transition-colors",
                  "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50",
                  active
                    ? "border-primary/45 bg-primary/5 ring-1 ring-primary/20"
                    : "border-border hover:border-muted-foreground/30 hover:bg-accent/50",
                )}
              >
                <span className="flex items-center gap-2 text-sm font-medium text-foreground">
                  <Icon className={cn("h-4 w-4", active ? "text-primary" : "text-muted-foreground")} aria-hidden="true" />
                  {t(`features_mode_${value}`)}
                </span>
                <span className="text-xs leading-relaxed text-muted-foreground">
                  {t(`features_mode_${value}_hint`)}
                </span>
              </button>
            );
          })}
        </div>

        <FeatureToggles idPrefix="features" form={form} />

        {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
        {message && <MessageLine kind={message.kind} message={message.text} />}
      </CardContent>
      <CardFooter>
        <p className="text-xs text-muted-foreground">
          {t(dirty ? "platform_unsaved" : "features_scope")}
        </p>
        <div className="flex gap-2">
          {dirty && (
            <Button variant="outline" disabled={saving} onClick={discard}>
              {t("platform_discard")}
            </Button>
          )}
          <Button disabled={!canSave} onClick={requestSave}>
            {saving ? <Loader2 className="animate-spin" /> : <Save />}
            {t("features_save")}
          </Button>
        </div>
      </CardFooter>

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title={t(`features_switch_title_${draft.mode}`)}
        description={t(`features_switch_desc_${draft.mode}`)}
        confirmLabel={t("features_switch_confirm")}
        confirmVariant="default"
        onConfirm={switchMode}
      >
        <div className="space-y-3 py-1 text-sm">
          <SyncOption
            label={t(`features_switch_sync_link_${draft.mode}`)}
            hint={t(`features_switch_sync_link_${draft.mode}_hint`)}
            checked={syncLink}
            onChange={setSyncLink}
          />
          {draft.customImages && (
            <SyncOption
              label={t(`features_switch_sync_submissions_${draft.mode}`)}
              hint={t(`features_switch_sync_submissions_${draft.mode}_hint`)}
              checked={syncSubmissions}
              onChange={setSyncSubmissions}
            />
          )}
        </div>
      </ConfirmDialog>
    </Card>
  );
}
