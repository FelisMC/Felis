import { useTranslation } from "react-i18next";
import { NavigationType, useBlocker, type BlockerFunction } from "react-router";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { hasUnsavedChanges } from "@/lib/hooks";

// Redirects by the panel itself use REPLACE and must not wait for an answer.
const leavesUnsavedPage: BlockerFunction = ({ currentLocation, nextLocation, historyAction }) =>
  hasUnsavedChanges() &&
  historyAction !== NavigationType.Replace &&
  currentLocation.pathname !== nextLocation.pathname;

/** UnsavedPrompt is the panel's single blocker, because the router supports only one at a time. */
export function UnsavedPrompt() {
  const { t } = useTranslation("common");
  const blocker = useBlocker(leavesUnsavedPage);
  const stay = () => blocker.reset?.();

  return (
    <Dialog open={blocker.state === "blocked"} onOpenChange={(open) => { if (!open) stay(); }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("unsaved_title")}</DialogTitle>
          <DialogDescription>{t("unsaved_body")}</DialogDescription>
        </DialogHeader>
        <ConfirmFooter
          onCancel={stay}
          onConfirm={() => blocker.proceed?.()}
          cancelLabel={t("unsaved_stay")}
          confirmLabel={t("unsaved_leave")}
        />
      </DialogContent>
    </Dialog>
  );
}
