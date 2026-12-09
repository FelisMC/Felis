import { useEffect, useState } from "react";
import { HardDrive, Loader2, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";
import { cn } from "@/lib/utils";
import { BUCKET_PATTERN, S3_URL_PATTERN, type OverviewQuery, type StorageMode } from "./setupForms.utils";

export function SetupStorageForm({ overview }: { overview: OverviewQuery }) {
  const { t } = useTranslation(["auth", "admin"]);
  const host = useHostTask(["storage-configure"]);
  const current = overview.data?.storage;
  const [mode, setMode] = useState<StorageMode>("local");
  const [endpoint, setEndpoint] = useState("");
  const [bucket, setBucket] = useState("");
  const [region, setRegion] = useState("");
  const [accessKey, setAccessKey] = useState("");
  const [secretKey, setSecretKey] = useState("");
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [triggeredId, setTriggeredId] = useState<string | null>(null);

  const changed =
    current !== undefined &&
    (mode !== current.mode ||
      (mode === "s3" &&
        (endpoint.trim() !== (current.endpoint ?? "") ||
          bucket.trim() !== (current.bucket ?? "") ||
          region.trim() !== (current.region ?? "") ||
          accessKey.trim() !== "" ||
          secretKey.trim() !== "")));
  const [hydratedStorage, setHydratedStorage] = useState(false);

  useEffect(() => {
    if (!current || (hydratedStorage && changed)) return;
    setMode((current.mode as StorageMode) || "local");
    setEndpoint(current.endpoint ?? "");
    setBucket(current.bucket ?? "");
    setRegion(current.region ?? "");
    setHydratedStorage(true);
  }, [current, hydratedStorage, changed]);

  const reloadOverview = overview.reload;
  useEffect(() => {
    if (triggeredId && host.task?.id === triggeredId && isJobSucceeded(host.task.state)) {
      reloadOverview();
    }
  }, [triggeredId, host.task?.id, host.task?.state, reloadOverview]);

  const endpointInvalid = mode === "s3" && endpoint.trim() !== "" && !S3_URL_PATTERN.test(endpoint.trim());
  const bucketInvalid = mode === "s3" && bucket.trim() !== "" && !BUCKET_PATTERN.test(bucket.trim());
  const s3Ready =
    mode === "local" ||
    (S3_URL_PATTERN.test(endpoint.trim()) &&
      BUCKET_PATTERN.test(bucket.trim()) &&
      accessKey.trim() !== "" &&
      secretKey.trim() !== "");

  async function applyStorage() {
    const params: Record<string, string> = { mode };
    let secrets: Record<string, string> | undefined;
    if (mode === "s3") {
      params.endpoint = endpoint.trim();
      params.bucket = bucket.trim();
      if (region.trim()) params.region = region.trim();
      secrets = { accessKey: accessKey.trim(), secretKey: secretKey.trim() };
    }
    const created = await host.start({ action: "storage-configure", params, secrets, confirmMaintenance: true });
    if (created) {
      setTriggeredId(created.id);
      setAccessKey("");
      setSecretKey("");
    }
  }

  return (
    <div className="space-y-5">
      <p className="rounded-md border border-border/80 bg-muted/25 px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground">
        {t("auth:setup_storage_policy_note")}
      </p>

      <div role="radiogroup" aria-label={t("admin:storage_title")} className="grid gap-3 md:grid-cols-2">
        {(["local", "s3"] as const).map((opt) => {
          const active = mode === opt;
          return (
            <button
              key={opt}
              type="button"
              role="radio"
              aria-checked={active}
              disabled={host.busy}
              onClick={() => setMode(opt)}
              className={cn(
                "flex flex-col gap-1.5 rounded-lg border p-4 text-left transition-colors disabled:opacity-50",
                active ? "border-primary/50 bg-primary/5" : "border-border bg-card/40 hover:bg-muted/40",
              )}
            >
              <span className="flex items-center gap-2 text-xs font-semibold text-foreground">
                <HardDrive className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
                {t(`admin:storage_${opt}`)}
              </span>
              <span className="text-[11px] leading-relaxed text-muted-foreground">
                {t(`auth:setup_storage_${opt}_desc`)}
              </span>
            </button>
          );
        })}
      </div>

      {mode === "s3" && (
        <div className="grid gap-4 border-t border-border/70 pt-5 md:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor="setup-storage-endpoint">{t("admin:offsite_endpoint")}</Label>
            <Input
              id="setup-storage-endpoint"
              value={endpoint}
              disabled={host.busy}
              aria-invalid={endpointInvalid || undefined}
              onChange={(e) => setEndpoint(e.target.value)}
              placeholder="https://s3.example.com"
            />
            {endpointInvalid && <p className="text-xs text-destructive">{t("admin:storage_endpoint_invalid")}</p>}
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-storage-bucket">{t("admin:offsite_bucket")}</Label>
            <Input
              id="setup-storage-bucket"
              value={bucket}
              disabled={host.busy}
              aria-invalid={bucketInvalid || undefined}
              onChange={(e) => setBucket(e.target.value)}
              placeholder="felis-uploads"
            />
            {bucketInvalid && <p className="text-xs text-destructive">{t("admin:storage_bucket_invalid")}</p>}
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-storage-region">{t("admin:offsite_region")}</Label>
            <Input
              id="setup-storage-region"
              value={region}
              disabled={host.busy}
              onChange={(e) => setRegion(e.target.value)}
              placeholder="us-east-1"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-storage-ak">{t("admin:offsite_access_key")}</Label>
            <Input
              id="setup-storage-ak"
              value={accessKey}
              autoComplete="off"
              disabled={host.busy}
              onChange={(e) => setAccessKey(e.target.value)}
            />
          </div>
          <div className="space-y-1.5 md:col-span-2">
            <Label htmlFor="setup-storage-sk">{t("admin:offsite_secret_key")}</Label>
            <Input
              id="setup-storage-sk"
              type="password"
              value={secretKey}
              autoComplete="off"
              disabled={host.busy}
              onChange={(e) => setSecretKey(e.target.value)}
            />
          </div>
        </div>
      )}

      <div className="flex justify-end border-t border-border/70 pt-4">
        <Button size="sm" disabled={!host.available || host.busy || !changed || !s3Ready} onClick={() => setConfirmOpen(true)}>
          {host.starting ? <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" /> : <Save className="mr-1.5 h-3.5 w-3.5" />}
          {t("admin:storage_apply")}
        </Button>
      </div>

      {host.error && <MessageLine kind="error" message={host.error} />}
      {triggeredId && host.task?.id === triggeredId && isJobSucceeded(host.task.state) && (
        <MessageLine kind="success" message={t("admin:node_control_stage_complete")} />
      )}
      {triggeredId && host.task?.id === triggeredId && isJobFailed(host.task.state) && (
        <MessageLine kind="error" message={host.task.error || t("admin:node_control_state_failed")} />
      )}

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title={t("admin:storage_confirm_title")}
        description={t("admin:storage_confirm")}
        confirmLabel={t("admin:storage_apply")}
        onConfirm={applyStorage}
      />
      {host.reauth.dialog}
    </div>
  );
}
