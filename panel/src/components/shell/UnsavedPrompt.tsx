import { useEffect, useState } from "react";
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
import { SystemSpace } from "@/lib/capabilities";
import { hasUnsavedChanges, leaveLosses, onLeaveQuestion } from "@/lib/hooks";

// The lobby page edits one space at a time and names it in the query; without a name it is the login space.
const spaceOf = (location: { search: string }) => new URLSearchParams(location.search).get("space") ?? SystemSpace.Login;

// Redirects by the panel itself use REPLACE and must not wait for an answer.
const leavesUnsavedPage: BlockerFunction = ({ currentLocation, nextLocation, historyAction }) =>
  hasUnsavedChanges() &&
  historyAction !== NavigationType.Replace &&
  (currentLocation.pathname !== nextLocation.pathname || spaceOf(currentLocation) !== spaceOf(nextLocation));

type Answer = (leave: boolean) => void;

// Read once per opening, because leaving clears the losses while the dialog still fades out.
function Losses() {
  const { t } = useTranslation("common");
  const [losses] = useState(leaveLosses);
  return losses.map((loss) => <span key={loss} className="block">{t(`leave_loses_${loss}`)}</span>);
}

/** UnsavedPrompt is the panel's single blocker, because the router supports only one at a time; it also asks for confirmLeave. */
export function UnsavedPrompt() {
  const { t } = useTranslation("common");
  const blocker = useBlocker(leavesUnsavedPage);
  const [asked, setAsked] = useState<{ answer: Answer } | null>(null);
  useEffect(
    () => onLeaveQuestion(() => new Promise<boolean>((resolve) => setAsked({ answer: resolve }))),
    [],
  );

  const stay = () => {
    asked?.answer(false);
    setAsked(null);
    blocker.reset?.();
  };
  const leave = () => {
    asked?.answer(true);
    setAsked(null);
    blocker.proceed?.();
  };

  return (
    <Dialog open={asked !== null || blocker.state === "blocked"} onOpenChange={(open) => { if (!open) stay(); }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("leave_title")}</DialogTitle>
          <DialogDescription><Losses /></DialogDescription>
        </DialogHeader>
        <ConfirmFooter
          onCancel={stay}
          onConfirm={leave}
          cancelLabel={t("unsaved_stay")}
          confirmLabel={t("unsaved_leave")}
        />
      </DialogContent>
    </Dialog>
  );
}
