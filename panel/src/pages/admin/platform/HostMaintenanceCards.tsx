import { useEffect, useState } from "react";
import { Cpu, KeyRound, Loader2, Save, Wrench } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { SettingToggleRow } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyField } from "@/components/CopyButton";
import { HostTaskCard, useHostTask } from "@/components/HostTask";
import { DEFAULT_NAMESPACE } from "@/lib/config";
import { isJobSucceeded } from "@/lib/domain";
import type { HostOverviewState } from "./hostConfig.utils";

const CREDENTIALS = ["ops", "velocity", "limbo", "build", "mod", "registry", "forwarding", "db"] as const;

/** CredentialsCard rotates one generated credential and restarts what reads it. */
export function CredentialsCard({ overview }: { overview: HostOverviewState }) {
  const { t } = useTranslation("admin");
  const host = useHostTask(["rotate-token"]);
  const [kind, setKind] = useState<(typeof CREDENTIALS)[number] | null>(null);
  if (host.unsupported) return null;
  const modTokenRotated = isJobSucceeded(host.task?.state) && host.task?.request.params?.kind === "mod";
  const namespace = overview.data?.namespace ?? DEFAULT_NAMESPACE;

  return (
    <>
      <HostTaskCard icon={KeyRound} title={t("credentials_title")} description={t("credentials_description")} host={host}>
        <ul className="divide-y divide-border rounded-lg border border-border">
          {CREDENTIALS.map((k) => (
            <li key={k} className="flex flex-wrap items-center justify-between gap-3 p-3">
              <div className="min-w-0 space-y-1">
                <p className="text-sm font-medium">{t(`credential_${k}`)}</p>
                <p className="text-xs leading-relaxed text-muted-foreground">{t(`credential_${k}_impact`)}</p>
              </div>
              <Button variant="outline" size="sm" disabled={!host.available || host.busy} onClick={() => setKind(k)}>
                {t("credentials_rotate")}
              </Button>
            </li>
          ))}
        </ul>
        {modTokenRotated && (
          <div className="space-y-2">
            <p className="text-sm leading-relaxed">{t("credential_mod_read")}</p>
            <CopyField
              text={`sudo k3s kubectl -n ${namespace} get secret felis-mod-token -o jsonpath='{.data.token}' | base64 -d`}
              label={t("common:copy")}
            />
          </div>
        )}
      </HostTaskCard>
      <ConfirmDialog
        open={kind !== null}
        onOpenChange={(open) => {
          if (!open) setKind(null);
        }}
        title={t("credentials_confirm_title", { name: kind ? t(`credential_${kind}`) : "" })}
        description={kind ? t(`credential_${kind}_impact`) : ""}
        confirmLabel={t("credentials_rotate")}
        onConfirm={async () => {
          if (kind) await host.start({ action: "rotate-token", params: { kind }, confirmMaintenance: true });
        }}
      />
    </>
  );
}

/** ProxyCard sets the game proxy's heap ceiling. */
export function ProxyCard({ overview }: { overview: HostOverviewState }) {
  const { t } = useTranslation("admin");
  const host = useHostTask(["host-settings"], overview.reload, (r) => !!r.params?.velocityXmx);
  const current = overview.data?.settings.velocityXmx ?? "";
  const [xmx, setXmx] = useState("");
  const [confirming, setConfirming] = useState(false);

  useEffect(() => {
    setXmx(current);
  }, [current]);

  const n = Number(xmx.replace(/[MG]$/, ""));
  const valid =
    /^[1-9][0-9]{0,4}[MG]$/.test(xmx) &&
    !(xmx.endsWith("M") && (n < 256 || n > 4096)) &&
    !(xmx.endsWith("G") && n > 4) &&
    xmx !== current;
  if (host.unsupported) return null;

  return (
    <>
      <HostTaskCard icon={Cpu} title={t("proxy_title")} description={t("proxy_description")} host={host}>
        <div className="flex flex-wrap items-end gap-3">
          <div className="w-40 space-y-2">
            <Label htmlFor="proxy-xmx">{t("proxy_heap")}</Label>
            <Input
              id="proxy-xmx"
              value={xmx}
              disabled={!current || host.busy}
              onChange={(e) => setXmx(e.target.value.trim().toUpperCase())}
              placeholder="1G"
            />
          </div>
          <Button disabled={!host.available || host.busy || !valid} onClick={() => setConfirming(true)}>
            {host.starting ? <Loader2 className="animate-spin" /> : <Save />}
            {t("proxy_apply")}
          </Button>
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">{t("proxy_heap_hint")}</p>
      </HostTaskCard>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t("proxy_confirm_title")}
        description={t("proxy_confirm")}
        confirmLabel={t("proxy_apply")}
        onConfirm={async () => {
          await host.start({ action: "host-settings", params: { velocityXmx: xmx }, confirmMaintenance: true });
        }}
      />
    </>
  );
}

// Preserve existing server settings; filling missing RCON configuration is opt-in.
export function ConvergeCard() {
  const { t } = useTranslation("admin");
  const host = useHostTask(["converge"]);
  const [rcon, setRcon] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const start = () => host.start({ action: "converge", params: { userRcon: String(rcon) }, confirmMaintenance: rcon });
  if (host.unsupported) return null;

  return (
    <>
      <HostTaskCard icon={Wrench} title={t("converge_title")} description={t("converge_description")} host={host}>
        <SettingToggleRow
          id="converge-rcon"
          className="rounded-lg border border-border p-4"
          label={t("converge_rcon")}
          hint={t("converge_rcon_hint")}
          control={<Switch id="converge-rcon" checked={rcon} disabled={host.busy} onCheckedChange={setRcon} />}
        />
        <Button
          disabled={!host.available || host.busy}
          onClick={() => (rcon ? setConfirming(true) : void start())}
        >
          {host.starting ? <Loader2 className="animate-spin" /> : <Wrench />}
          {t("converge_run")}
        </Button>
      </HostTaskCard>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t("converge_confirm_title")}
        description={t("converge_rcon_hint")}
        confirmLabel={t("converge_run")}
        onConfirm={async () => {
          await start();
        }}
      />
    </>
  );
}
