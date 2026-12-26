import { useEffect, useState } from "react";
import { HardDrive, Loader2, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import type { HostOverviewState } from "@/pages/admin/platform/hostConfig.utils";
import { S3Fields, STORAGE_MODES, useStorageForm } from "@/pages/admin/platform/storageForm";
import { SetupOptionCard } from "./SetupOptionCard";
import { SetupTaskMessage } from "./SetupTaskMessage";
import type { ReportDirty } from "./useStepLeave";

export function SetupStorageForm({ overview, onDirty }: { overview: HostOverviewState; onDirty: ReportDirty }) {
  const { t } = useTranslation(["auth", "admin"]);
  const form = useStorageForm(overview);
  const { host, current, draft, dirty } = form;
  const [confirming, setConfirming] = useState(false);

  useEffect(() => {
    onDirty("storage", dirty);
  }, [onDirty, dirty]);

  return (
    <div className="space-y-5">
      <p className="rounded-md border border-border/80 bg-muted/25 px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground">
        {t("auth:setup_storage_policy_note")}
      </p>

      <div role="radiogroup" aria-label={t("admin:storage_title")} className="grid gap-3 md:grid-cols-2">
        {STORAGE_MODES.map((mode) => (
          <SetupOptionCard
            key={mode}
            active={current !== undefined && draft.mode === mode}
            icon={HardDrive}
            title={t(`admin:storage_${mode}`)}
            description={t(`auth:setup_storage_${mode}_desc`)}
            disabled={host.busy || !current}
            onSelect={() => form.set({ mode })}
          />
        ))}
      </div>

      {draft.mode === "s3" && <S3Fields idPrefix="setup-storage" form={form} className="border-t border-border/70 pt-5" />}

      <div className="flex justify-end border-t border-border/70 pt-4">
        <Button size="sm" disabled={!host.available || host.busy || !form.valid} onClick={() => setConfirming(true)}>
          {host.starting ? <Loader2 className="animate-spin" /> : <Save />}
          {t("admin:storage_apply")}
        </Button>
      </div>

      <SetupTaskMessage host={host} />

      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t("admin:storage_confirm_title")}
        description={t("admin:storage_confirm")}
        confirmLabel={t("admin:storage_apply")}
        onConfirm={form.apply}
      />
    </div>
  );
}
