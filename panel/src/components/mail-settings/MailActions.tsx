import { useState } from "react";
import { Loader2, RotateCcw, Save, Send } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import type { MailSettingsForm } from "./useMailSettings";

export function MailActions({ form }: { form: MailSettingsForm }) {
  const { t } = useTranslation("admin");
  const { saved, disabled, valid, dirty, busy, test, save, clear } = form;
  const [confirmClear, setConfirmClear] = useState(false);
  return (
    <div className="flex flex-wrap gap-2">
      {saved?.source === "panel" && (
        <Button variant="outline" disabled={disabled} onClick={() => setConfirmClear(true)}>
          <RotateCcw />
          {t("mail_clear")}
        </Button>
      )}
      <Button variant="outline" disabled={disabled || !valid} onClick={() => void test()}>
        {busy === "test" ? <Loader2 className="animate-spin" /> : <Send />}
        {t("mail_test")}
      </Button>
      <Button disabled={disabled || !valid || !dirty} onClick={() => void save()}>
        {busy === "save" ? <Loader2 className="animate-spin" /> : <Save />}
        {t(busy === "save" ? "mail_saving" : "mail_save")}
      </Button>
      <ConfirmDialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title={t("mail_clear")}
        description={t("mail_clear_confirm")}
        confirmLabel={t("mail_clear")}
        onConfirm={clear}
      />
    </div>
  );
}
