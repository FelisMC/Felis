import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";

export function RejectSubmissionDialog({
  open,
  onClose,
  onReject,
}: {
  open: boolean;
  onClose: () => void;
  onReject: (reason: string) => Promise<void>;
}) {
  const { t } = useTranslation("admin");
  const [reason, setReason] = useState("");

  function onOpenChange(next: boolean) {
    if (next) return;
    setReason("");
    onClose();
  }

  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onOpenChange}
      title={t("reject_dialog_title")}
      description={t("reject_dialog_desc")}
      confirmLabel={t("reject_dialog_submit")}
      confirmDisabled={!reason.trim()}
      onConfirm={() => onReject(reason.trim())}
    >
      <div className="space-y-2">
        <Label htmlFor="rejectReasonInput">{t("reject_reason_label")} *</Label>
        <Textarea
          id="rejectReasonInput"
          placeholder={t("reject_reason_placeholder")}
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          maxLength={1000}
          required
        />
      </div>
    </ConfirmDialog>
  );
}
