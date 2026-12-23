import type { LucideIcon } from "lucide-react";
import { Boxes, DoorOpen } from "lucide-react";
import { useTranslation } from "react-i18next";
import { EulaCheckbox } from "@/components/SoftwarePicker";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import type { FeaturesForm } from "./useFeaturesForm";

function FeatureToggle({ id, icon: Icon, label, hint, checked, disabled, onChange }: {
  id: string;
  icon: LucideIcon;
  label: string;
  hint: string;
  checked: boolean;
  disabled: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <div className="flex items-start justify-between gap-3 rounded-lg border border-border px-3.5 py-2.5">
      <div className="min-w-0 space-y-0.5">
        <Label htmlFor={id} className="flex items-center gap-1.5 text-sm">
          <Icon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
          {label}
        </Label>
        <p className="text-xs leading-relaxed text-muted-foreground">{hint}</p>
      </div>
      <Switch id={id} checked={checked} disabled={disabled} onCheckedChange={onChange} />
    </div>
  );
}

export function FeatureToggles({ idPrefix, form }: { idPrefix: string; form: FeaturesForm }) {
  const { t } = useTranslation("admin");
  const { saved, draft, change, needsLobbyEula, lobbyEula, setLobbyEula, busy } = form;
  const lobbyAvailable = saved?.lobbyAvailable === true;
  return (
    <>
      <div className="grid gap-3 sm:grid-cols-2">
        <FeatureToggle
          id={`${idPrefix}-use-lobby`}
          icon={DoorOpen}
          label={t("features_lobby_label")}
          hint={t(saved && !lobbyAvailable ? "features_lobby_unavailable" : "features_lobby_hint")}
          checked={lobbyAvailable && draft.useLobby}
          disabled={busy || !lobbyAvailable}
          onChange={(useLobby) => change({ useLobby })}
        />
        <FeatureToggle
          id={`${idPrefix}-custom-images`}
          icon={Boxes}
          label={t("features_custom_images_label")}
          hint={t("features_custom_images_hint")}
          checked={draft.customImages}
          disabled={busy}
          onChange={(customImages) => change({ customImages })}
        />
      </div>
      {needsLobbyEula && (
        <div className="rounded-lg border border-border px-3.5 py-2.5">
          <EulaCheckbox checked={lobbyEula} onChange={setLobbyEula} disabled={busy} />
        </div>
      )}
    </>
  );
}
