import { useState } from "react";
import { HardDriveUpload, Loader2, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { HostTaskCard } from "@/components/HostTask";
import { useUnsavedGuard } from "@/lib/hooks";
import { Choice } from "./Choice";
import type { HostOverviewState } from "./hostConfig.utils";
import { S3Fields, STORAGE_MODES, useStorageForm } from "./storageForm";

/** StorageCard chooses where build-context uploads are kept. */
export function StorageCard({ overview }: { overview: HostOverviewState }) {
  const { t } = useTranslation("admin");
  const form = useStorageForm(overview);
  const { host, current, draft } = form;
  const [confirming, setConfirming] = useState(false);
  useUnsavedGuard(!host.running && (draft.accessKey !== "" || draft.secretKey !== ""));

  return (
    <>
      <HostTaskCard
        icon={HardDriveUpload}
        title={t("storage_title")}
        badge={current && <Badge variant="muted">{current.mode === "s3" ? `s3://${current.bucket}` : t("storage_local")}</Badge>}
        description={t("storage_description")}
        host={host}
      >
        <Choice
          value={draft.mode}
          options={STORAGE_MODES}
          onChange={(mode) => form.set({ mode })}
          disabled={host.busy}
          label={t("storage_mode")}
          describe={(mode) => t(`storage_${mode}`)}
        />
        {draft.mode === "s3" && <S3Fields idPrefix="storage" form={form} />}
        <Button disabled={!host.available || host.busy || !form.valid} onClick={() => setConfirming(true)}>
          {host.starting ? <Loader2 className="animate-spin" /> : <Save />}
          {t("storage_apply")}
        </Button>
      </HostTaskCard>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t("storage_confirm_title")}
        description={t("storage_confirm")}
        confirmLabel={t("storage_apply")}
        confirmVariant="default"
        onConfirm={form.apply}
      />
    </>
  );
}
