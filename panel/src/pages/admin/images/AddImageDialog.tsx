import { useState, type SubmitEvent } from "react";
import { Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { MessageLine } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { api, humanizeError } from "@/lib/api";

export function AddImageDialog({ onAdded }: { onAdded: () => void }) {
  const { t } = useTranslation("admin");
  const [open, setOpen] = useState(false);
  const [imageRef, setImageRef] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  function close() {
    setOpen(false);
    setImageRef("");
    setError(null);
  }

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    setSubmitting(true);
    setError(null);
    try {
      await api.addImage(imageRef.trim());
      close();
      onAdded();
    } catch (err) {
      setError(humanizeError(err));
    } finally {
      setSubmitting(false);
    }
  }

  function onOpenChange(next: boolean) {
    if (next) setOpen(true);
    else if (!submitting) close();
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button size="sm" className="shrink-0">
          <Plus /> {t("add_image_btn")}
        </Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("add_image_title")}</DialogTitle>
          <DialogDescription>{t("add_image_desc")}</DialogDescription>
        </DialogHeader>
        <form onSubmit={(e) => void submit(e)} className="space-y-4">
          <FormField id="imageRefInput" label={`${t("image_ref_label")} *`}>
            <Input
              id="imageRefInput"
              placeholder={t("image_ref_placeholder")}
              value={imageRef}
              onChange={(e) => setImageRef(e.target.value)}
              disabled={submitting}
              required
            />
          </FormField>
          {error && <MessageLine kind="error" message={error} compact />}
          <ConfirmFooter
            onCancel={close}
            disabled={!imageRef.trim()}
            loading={submitting}
            cancelLabel={t("common:cancel")}
            confirmLabel={t("add_image_btn")}
            confirmVariant="default"
          />
        </form>
      </DialogContent>
    </Dialog>
  );
}
