import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { STATUS_POLL_FAST_MS, usePolling } from "@/lib/hooks";
import { useTier } from "@/lib/tier";

/** SessionEndedDialog holds a page with unsaved edits until another tab has signed in again. */
export function SessionEndedDialog() {
  const { t } = useTranslation("auth");
  const { refresh, revalidate } = useTier();
  usePolling(revalidate, STATUS_POLL_FAST_MS);

  return (
    <Dialog open>
      <DialogContent hideClose>
        <DialogHeader>
          <DialogTitle>{t("session_ended_title")}</DialogTitle>
          <DialogDescription>{t("session_ended_unsaved")}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={() => void refresh()}>
            {t("session_ended_leave")}
          </Button>
          <Button asChild>
            <a href="/login" target="_blank" rel="noopener">
              {t("session_ended_sign_in")}
            </a>
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
