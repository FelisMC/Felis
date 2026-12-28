import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ModeSwitchDialog } from "./ModeSwitchDialog";
import type { FeaturesConfirmation } from "./platformMode.utils";
import type { FeaturesForm } from "./useFeaturesForm";

/** FeaturesConfirmDialogs explains a mode switch or a lobby shutdown and saves the draft once confirmed. */
export function FeaturesConfirmDialogs({ form, confirming, onClose }: {
  form: FeaturesForm;
  confirming: FeaturesConfirmation | null;
  onClose: () => void;
}) {
  const { t } = useTranslation("admin");

  function onOpenChange(open: boolean) {
    if (!open) onClose();
  }

  return (
    <>
      <ModeSwitchDialog form={form} open={confirming === "mode"} onOpenChange={onOpenChange} />
      <ConfirmDialog
        open={confirming === "lobby"}
        onOpenChange={onOpenChange}
        title={t("features_lobby_off_title")}
        description={t("features_lobby_off_notice")}
        confirmLabel={t("features_lobby_off_confirm")}
        onConfirm={() => form.commit()}
      />
    </>
  );
}
