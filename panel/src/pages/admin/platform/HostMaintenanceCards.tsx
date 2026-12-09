import { useEffect, useState } from "react";
import { Cpu, KeyRound, Loader2, Save, Wrench } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { HostTaskNotice, HostTaskStatus, useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import type { HostOverviewState } from "./hostConfig.shared";

const CREDENTIALS = ["ops", "velocity", "limbo", "build", "registry", "forwarding", "db"] as const;

/** CredentialsCard replaces one generated credential and restarts what reads it. Each
 *  row says what the rotation interrupts. */
export function CredentialsCard() {
  const { t } = useTranslation("admin");
  const host = useHostTask(["rotate-token"]);
  const [kind, setKind] = useState<(typeof CREDENTIALS)[number] | null>(null);
  if (host.unsupported) return null;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <KeyRound className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("credentials_title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">{t("credentials_description")}</p>
        <HostTaskNotice otherRunning={host.otherRunning} available={host.available} loading={host.loading} />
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
        {host.error && <MessageLine kind="error" message={host.error} />}
        {host.task && <HostTaskStatus task={host.task} />}
      </CardContent>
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
      {host.reauth.dialog}
    </Card>
  );
}

/** ProxyCard sets the game proxy's heap ceiling; a change restarts the proxy, which
 *  disconnects every player. */
export function ProxyCard({ overview }: { overview: HostOverviewState }) {
  const { t } = useTranslation("admin");
  const host = useHostTask(["host-settings"]);
  const current = overview.data?.settings.velocityXmx ?? "";
  const [xmx, setXmx] = useState("");
  const [confirming, setConfirming] = useState(false);

  useEffect(() => {
    setXmx(current);
  }, [current]);

  const n = Number(xmx.replace(/[MG]$/, ""));
  const valid =
    /^[1-9][0-9]{0,4}[MG]$/.test(xmx) &&
    !(xmx.endsWith("M") && n < 256) &&
    !(xmx.endsWith("G") && n > 64) &&
    xmx !== current;
  if (host.unsupported) return null;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Cpu className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("proxy_title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">{t("proxy_description")}</p>
        <HostTaskNotice otherRunning={host.otherRunning} available={host.available} loading={host.loading} />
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
        {host.error && <MessageLine kind="error" message={host.error} />}
        {host.task && <HostTaskStatus task={host.task} />}
      </CardContent>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t("proxy_confirm_title")}
        description={t("proxy_confirm")}
        confirmLabel={t("proxy_apply")}
        onConfirm={async () => {
          const started = await host.start({
            action: "host-settings",
            params: { velocityXmx: xmx },
            confirmMaintenance: true,
          });
          if (started) overview.reload();
        }}
      />
      {host.reauth.dialog}
    </Card>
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
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Wrench className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("converge_title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-5">
        <p className="text-sm leading-relaxed text-muted-foreground">{t("converge_description")}</p>
        <HostTaskNotice otherRunning={host.otherRunning} available={host.available} loading={host.loading} />
        <div className="flex items-start justify-between gap-4 rounded-lg border border-border p-4">
          <div className="space-y-1">
            <Label htmlFor="converge-rcon">{t("converge_rcon")}</Label>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("converge_rcon_hint")}</p>
          </div>
          <Switch id="converge-rcon" checked={rcon} disabled={host.busy} onCheckedChange={setRcon} />
        </div>
        <Button
          disabled={!host.available || host.busy}
          onClick={() => (rcon ? setConfirming(true) : void start())}
        >
          {host.starting ? <Loader2 className="animate-spin" /> : <Wrench />}
          {t("converge_run")}
        </Button>
        {host.error && <MessageLine kind="error" message={host.error} />}
        {host.task && <HostTaskStatus task={host.task} />}
      </CardContent>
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
      {host.reauth.dialog}
    </Card>
  );
}
