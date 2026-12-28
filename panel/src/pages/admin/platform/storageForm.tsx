import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { useHostTask } from "@/components/HostTask";
import { api } from "@/lib/api";
import { useAsyncAction, useStable } from "@/lib/hooks";
import { sameValue } from "@/lib/rebase";
import type { HostOverview } from "@/lib/types";
import { cn } from "@/lib/utils";
import { BUCKET_RE, S3_ENDPOINT_RE, type HostOverviewState } from "./hostConfig.utils";

export const STORAGE_MODES = ["local", "s3"] as const;

const EMPTY_DRAFT = {
  mode: "local" as HostOverview["storage"]["mode"],
  endpoint: "",
  bucket: "",
  region: "",
  accessKey: "",
  secretKey: "",
};

/** useStorageForm edits where uploads are kept and applies it as a host task; the draft follows the saved settings. */
export function useStorageForm(overview: HostOverviewState) {
  const { t } = useTranslation("admin");
  const [draft, setDraft] = useState(EMPTY_DRAFT);
  const { reload } = overview;
  const applied = useCallback(() => {
    setDraft((previous) => ({ ...previous, accessKey: "", secretKey: "" }));
    reload();
  }, [reload]);
  const task = useHostTask(["storage-configure"], applied);
  const reread = useAsyncAction();
  const host = {
    ...task,
    starting: task.starting || reread.busy,
    busy: task.busy || reread.busy,
    error: reread.message?.text ?? task.error,
  };
  const current = useStable(overview.data?.storage);

  useEffect(() => {
    if (current) setDraft({ ...EMPTY_DRAFT, ...current });
  }, [current]);

  const { mode, endpoint, bucket, region, accessKey, secretKey } = draft;
  const endpointValid = S3_ENDPOINT_RE.test(endpoint);
  const bucketValid = BUCKET_RE.test(bucket);
  const s3Valid = endpointValid && bucketValid && accessKey !== "" && secretKey !== "";
  const valid = current !== undefined && (mode === "local" ? current.mode === "s3" : s3Valid);
  const dirty = current !== undefined && JSON.stringify(draft) !== JSON.stringify({ ...EMPTY_DRAFT, ...current });

  function set(change: Partial<typeof draft>) {
    setDraft((previous) => ({ ...previous, ...change }));
  }

  async function apply() {
    const latest = await reread.run(api.hostOverview);
    if (!latest) return;
    if (!sameValue(latest.storage, current)) {
      overview.reload();
      reread.setMessage({ kind: "error", text: t("host_settings_changed") });
      return;
    }
    await host.start({
      action: "storage-configure",
      params: mode === "s3" ? { mode, endpoint, bucket, region } : { mode },
      secrets: mode === "s3" ? { accessKey, secretKey } : undefined,
      confirmMaintenance: true,
    });
  }

  return { host, current, draft, set, endpointValid, bucketValid, valid, dirty, apply };
}

export function S3Fields({ idPrefix, form, className }: {
  idPrefix: string;
  form: ReturnType<typeof useStorageForm>;
  className?: string;
}) {
  const { t } = useTranslation("admin");
  const { draft, set, endpointValid, bucketValid } = form;
  const disabled = form.host.busy;
  const endpointInvalid = draft.endpoint !== "" && !endpointValid;
  const bucketInvalid = draft.bucket !== "" && !bucketValid;
  return (
    <div className={cn("grid gap-4 md:grid-cols-2", className)}>
      <FormField
        id={`${idPrefix}-endpoint`}
        label={t("offsite_endpoint")}
        error={endpointInvalid ? t("storage_endpoint_invalid") : null}
      >
        <Input
          id={`${idPrefix}-endpoint`}
          value={draft.endpoint}
          disabled={disabled}
          aria-invalid={endpointInvalid || undefined}
          onChange={(e) => set({ endpoint: e.target.value.trim() })}
          placeholder="https://s3.example.com"
        />
      </FormField>
      <FormField
        id={`${idPrefix}-bucket`}
        label={t("offsite_bucket")}
        error={bucketInvalid ? t("storage_bucket_invalid") : null}
      >
        <Input
          id={`${idPrefix}-bucket`}
          value={draft.bucket}
          disabled={disabled}
          aria-invalid={bucketInvalid || undefined}
          onChange={(e) => set({ bucket: e.target.value.trim() })}
          placeholder="felis-uploads"
        />
      </FormField>
      <FormField id={`${idPrefix}-region`} label={t("offsite_region")}>
        <Input
          id={`${idPrefix}-region`}
          value={draft.region}
          disabled={disabled}
          onChange={(e) => set({ region: e.target.value.trim() })}
          placeholder="auto"
        />
      </FormField>
      <FormField id={`${idPrefix}-access`} label={t("offsite_access_key")}>
        <Input
          id={`${idPrefix}-access`}
          value={draft.accessKey}
          autoComplete="off"
          disabled={disabled}
          onChange={(e) => set({ accessKey: e.target.value.trim() })}
        />
      </FormField>
      <FormField id={`${idPrefix}-secret`} label={t("offsite_secret_key")} hint={t("storage_keys_hint")} className="md:col-span-2">
        <Input
          id={`${idPrefix}-secret`}
          type="password"
          value={draft.secretKey}
          autoComplete="off"
          disabled={disabled}
          onChange={(e) => set({ secretKey: e.target.value.trim() })}
        />
      </FormField>
    </div>
  );
}
