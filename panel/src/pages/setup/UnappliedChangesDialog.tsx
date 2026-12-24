import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import type { PendingLeave } from "./useStepLeave";

export function UnappliedChangesDialog({ pending, onStay }: { pending: PendingLeave | null; onStay: () => void }) {
  const { t } = useTranslation("auth");
  return (
    <ConfirmDialog
      open={pending !== null}
      onOpenChange={(open) => {
        if (!open) onStay();
      }}
      title={t("setup_unapplied_title")}
      description={t(pending?.leavesWizard ? "setup_unapplied_finish_desc" : "setup_unapplied_desc")}
      confirmLabel={t("setup_unapplied_continue")}
      cancelLabel={t("setup_unapplied_back")}
      confirmVariant="default"
      onConfirm={async () => pending?.go()}
    >
      <ul className="list-disc space-y-1 pl-5 text-sm">
        {pending?.steps.map((step) => <li key={step}>{t(`setup_wizard_${step}`)}</li>)}
      </ul>
    </ConfirmDialog>
  );
}
