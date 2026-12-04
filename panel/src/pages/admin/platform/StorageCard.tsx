import { useEffect, useState } from "react";
import { HardDriveUpload, Loader2, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { HostTaskNotice, HostTaskStatus, useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { useUnsavedGuard } from "@/lib/hooks";
import { Choice, type HostOverviewState } from "./hostConfig.shared";

/** StorageCard chooses where build-context uploads are kept: the uploads volume on this
 *  host, or an S3-compatible bucket. Existing uploads are not moved. */
export function StorageCard({ overview }: { overview: HostOverviewState }) {
  const { t } = useTranslation("admin");
  const host = useHostTask(["storage-configure"]);
  const current = overview.data?.storage;
  const [mode, setMode] = useState<"local" | "s3">("local");
  const [endpoint, setEndpoint] = useState("");
  const [bucket, setBucket] = useState("");
  const [region, setRegion] = useState("");
  const [accessKey, setAccessKey] = useState("");
  const [secretKey, setSecretKey] = useState("");
  const [confirming, setConfirming] = useState(false);

  useEffect(() => {
    if (current) {
      setMode(current.mode);
      setEndpoint(current.endpoint ?? "");
      setBucket(current.bucket ?? "");
      setRegion(current.region ?? "");
    }
  }, [current]);

  useUnsavedGuard(accessKey !== "" || secretKey !== "");
  const endpointInvalid = mode === "s3" && endpoint !== "" && !/^https?:\/\/\S+$/.test(endpoint);
  const bucketInvalid = mode === "s3" && bucket !== "" && !/^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/.test(bucket);
  const s3Valid =
    /^https?:\/\/\S+$/.test(endpoint) &&
    /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/.test(bucket) &&
    !!accessKey &&
    !!secretKey;
  const valid = mode === "local" ? current?.mode !== "local" : s3Valid;

  return (
    <Card>
      <CardHeader className="flex-row flex-wrap items-center gap-3">
        <CardTitle className="flex items-center gap-2">
          <HardDriveUpload className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("storage_title")}
        </CardTitle>
        {current && (
          <Badge variant="muted">
            {current.mode === "s3" ? `s3://${current.bucket}` : t("storage_local")}
          </Badge>
        )}
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">{t("storage_description")}</p>
        <HostTaskNotice otherRunning={host.otherRunning} available={host.available} loading={host.loading} />
        <Choice
          value={mode}
          options={["local", "s3"] as const}
          onChange={setMode}
          disabled={host.busy}
          label={t("storage_mode")}
          describe={(m) => t(m === "s3" ? "storage_s3" : "storage_local")}
        />
        {mode === "s3" && (
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="storage-endpoint">{t("offsite_endpoint")}</Label>
              <Input
                id="storage-endpoint"
                value={endpoint}
                disabled={host.busy}
                aria-invalid={endpointInvalid || undefined}
                onChange={(e) => setEndpoint(e.target.value.trim())}
                placeholder="https://s3.example.com"
              />
              {endpointInvalid && <p className="text-xs text-destructive">{t("storage_endpoint_invalid")}</p>}
            </div>
            <div className="space-y-2">
              <Label htmlFor="storage-bucket">{t("offsite_bucket")}</Label>
              <Input
                id="storage-bucket"
                value={bucket}
                disabled={host.busy}
                aria-invalid={bucketInvalid || undefined}
                onChange={(e) => setBucket(e.target.value.trim())}
              />
              {bucketInvalid && <p className="text-xs text-destructive">{t("storage_bucket_invalid")}</p>}
            </div>
            <div className="space-y-2">
              <Label htmlFor="storage-region">{t("offsite_region")}</Label>
              <Input
                id="storage-region"
                value={region}
                disabled={host.busy}
                onChange={(e) => setRegion(e.target.value.trim())}
                placeholder="auto"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="storage-access">{t("offsite_access_key")}</Label>
              <Input
                id="storage-access"
                value={accessKey}
                autoComplete="off"
                disabled={host.busy}
                onChange={(e) => setAccessKey(e.target.value.trim())}
              />
            </div>
            <div className="space-y-2 md:col-span-2">
              <Label htmlFor="storage-secret">{t("offsite_secret_key")}</Label>
              <Input
                id="storage-secret"
                type="password"
                value={secretKey}
                autoComplete="off"
                disabled={host.busy}
                onChange={(e) => setSecretKey(e.target.value.trim())}
              />
              <p className="text-xs text-muted-foreground">{t("storage_keys_hint")}</p>
            </div>
          </div>
        )}
        <Button disabled={!host.available || host.busy || !valid} onClick={() => setConfirming(true)}>
          {host.starting ? <Loader2 className="animate-spin" /> : <Save />}
          {t("storage_apply")}
        </Button>
        {host.error && <MessageLine kind="error" message={host.error} />}
        {host.task && <HostTaskStatus task={host.task} />}
      </CardContent>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t("storage_confirm_title")}
        description={t("storage_confirm")}
        confirmLabel={t("storage_apply")}
        confirmVariant="default"
        onConfirm={async () => {
          const params: Record<string, string> = { mode };
          if (mode === "s3") Object.assign(params, { endpoint, bucket, ...(region ? { region } : {}) });
          const started = await host.start({
            action: "storage-configure",
            params,
            secrets: mode === "s3" ? { accessKey, secretKey } : undefined,
            confirmMaintenance: true,
          });
          if (started) {
            setAccessKey("");
            setSecretKey("");
            overview.reload();
          }
        }}
      />
      {host.reauth.dialog}
    </Card>
  );
}
