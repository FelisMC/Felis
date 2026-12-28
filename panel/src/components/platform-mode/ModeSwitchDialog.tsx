import { useState } from "react";
import { AlertTriangle } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { Checkbox } from "@/components/ui/checkbox";
import { api } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import { countOpenToClaims } from "./platformMode.utils";
import type { FeaturesForm } from "./useFeaturesForm";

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

function SwitchWarning({ text }: { text: string }) {
  return (
    <p className="flex items-start gap-1.5 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-xs leading-relaxed">
      <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-700 dark:text-amber-300" aria-hidden="true" />
      {text}
    </p>
  );
}

/** ClaimWarning warns about the servers that community mode opens to claims. */
function ClaimWarning() {
  const { t } = useTranslation("admin");
  const fleet = useAsync(api.fleet, []);
  const count = fleet.data ? countOpenToClaims(fleet.data) : null;
  if (count === 0 || (fleet.loading && !fleet.data)) return null;
  return (
    <SwitchWarning
      text={count === null ? t("features_switch_claims_unknown") : t("features_switch_claims", { count })}
    />
  );
}

/** ModeSwitchDialog explains what the drafted runtime mode changes and saves it once confirmed. */
export function ModeSwitchDialog({ form, open, onOpenChange }: {
  form: FeaturesForm;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation("admin");
  const { draft, lobbyTurnsOff, commit } = form;
  const [syncLink, setSyncLink] = useState(true);
  const [syncSubmissions, setSyncSubmissions] = useState(true);

  function setOpen(next: boolean) {
    if (!next) {
      setSyncLink(true);
      setSyncSubmissions(true);
    }
    onOpenChange(next);
  }

  function switchMode() {
    return commit({
      syncRequireAccountLink: syncLink,
      allowSubmissions: draft.customImages && syncSubmissions ? draft.mode === "community" : draft.allowSubmissions,
    });
  }

  return (
    <ConfirmDialog
      open={open}
      onOpenChange={setOpen}
      title={t(`features_switch_title_${draft.mode}`)}
      description={t(`features_switch_desc_${draft.mode}`)}
      confirmLabel={t("features_switch_confirm")}
      confirmVariant="default"
      onConfirm={switchMode}
    >
      <div className="space-y-3 py-1 text-sm">
        {draft.mode === "community" && <ClaimWarning />}
        {lobbyTurnsOff && <SwitchWarning text={t("features_lobby_off_notice")} />}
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
  );
}
