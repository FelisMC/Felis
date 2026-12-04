import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";

interface RejectSubmissionDialogProps {
  open: boolean;
  reason: string;
  busy: boolean;
  rejecting: boolean;
  onOpenChange: (open: boolean) => void;
  onReasonChange: (reason: string) => void;
  onSubmit: (e?: React.FormEvent) => void;
}

export function RejectSubmissionDialog({
  open,
  reason,
  busy,
  rejecting,
  onOpenChange,
  onReasonChange,
  onSubmit,
}: RejectSubmissionDialogProps) {
  const { t } = useTranslation("admin");

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("reject_dialog_title")}</DialogTitle>
          <DialogDescription>{t("reject_dialog_desc")}</DialogDescription>
        </DialogHeader>
        <form onSubmit={onSubmit} className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="rejectReasonInput">{t("reject_reason_label")} *</Label>
            <Textarea
              id="rejectReasonInput"
              placeholder={t("reject_reason_placeholder")}
              value={reason}
              onChange={(e) => onReasonChange(e.target.value)}
              maxLength={1000}
              disabled={busy}
              required
            />
          </div>
          <ConfirmFooter
            onCancel={() => onOpenChange(false)}
            onConfirm={() => onSubmit()}
            disabled={busy || !reason.trim()}
            loading={rejecting}
            cancelLabel={t("common:cancel")}
            confirmLabel={t("reject_dialog_submit")}
            confirmVariant="destructive"
          />
        </form>
      </DialogContent>
    </Dialog>
  );
}
