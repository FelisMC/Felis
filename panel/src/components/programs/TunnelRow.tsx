import { useId } from "react";
import { Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { ServerSelect } from "@/components/ServerSelect";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { FrpTunnel } from "@/lib/types";
import { MAX_TUNNEL_NAME, type TunnelDraft, type TunnelIssue, type TunnelTarget } from "./frp.utils";
import type { ReachableServer } from "./reachableServers";

interface TunnelRowProps {
  tunnel: TunnelDraft;
  issue: TunnelIssue | null;
  targets: TunnelTarget[];
  /** null while the servers are unknown. */
  servers: ReachableServer[] | null;
  disabled: boolean;
  onChange: (change: Partial<TunnelDraft>) => void;
  onRemove: () => void;
}

const portKey = (protocol: string, port: number | string) => `${port}/${protocol.toUpperCase()}`;

export function TunnelRow({ tunnel, issue, targets, servers, disabled, onChange, onRemove }: TunnelRowProps) {
  const { t } = useTranslation("programs");
  const id = useId();
  const offered = targets.includes(tunnel.target) ? targets : [tunnel.target, ...targets];

  function changeTarget(target: TunnelTarget) {
    onChange({ target, server: "", address: "", port: "", ...(target === "game" && { protocol: "tcp" }) });
  }

  return (
    <li className="grid gap-3 rounded-lg border border-border p-3">
      <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_9rem_auto] sm:items-end">
        <div className="grid gap-1.5">
          <Label htmlFor={`${id}-name`} className="text-xs">{t("tunnel_name")}</Label>
          <Input
            id={`${id}-name`}
            autoComplete="off"
            spellCheck={false}
            maxLength={MAX_TUNNEL_NAME}
            value={tunnel.name}
            disabled={disabled}
            onChange={(e) => onChange({ name: e.target.value })}
            aria-invalid={issue === "name" || issue === "name_taken" || undefined}
          />
        </div>
        <div className="grid gap-1.5">
          <Label htmlFor={`${id}-target`} className="text-xs">{t("tunnel_target")}</Label>
          <Select value={tunnel.target} disabled={disabled} onValueChange={(v) => changeTarget(v as TunnelTarget)}>
            <SelectTrigger id={`${id}-target`}><SelectValue /></SelectTrigger>
            <SelectContent>
              {offered.map((target) => <SelectItem key={target} value={target}>{t(`target_${target}`)}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        <div className="grid gap-1.5">
          <Label htmlFor={`${id}-remote`} className="text-xs">{t("tunnel_remote_port")}</Label>
          <Input
            id={`${id}-remote`}
            inputMode="numeric"
            autoComplete="off"
            placeholder={t("tunnel_remote_auto")}
            value={tunnel.remotePort}
            disabled={disabled}
            onChange={(e) => onChange({ remotePort: e.target.value })}
            aria-invalid={issue === "remote_port" || undefined}
          />
        </div>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="justify-self-end"
          disabled={disabled}
          aria-label={t("tunnel_remove", { name: tunnel.name })}
          onClick={onRemove}
        >
          <Trash2 className="h-4 w-4" />
        </Button>
      </div>

      {tunnel.target === "game" && <p className="text-xs leading-relaxed text-muted-foreground">{t("target_game_hint")}</p>}
      {tunnel.target === "server" && (
        <ServerTarget id={id} tunnel={tunnel} servers={servers} disabled={disabled} onChange={onChange} />
      )}
      {tunnel.target === "address" && <AddressTarget id={id} tunnel={tunnel} issue={issue} disabled={disabled} onChange={onChange} />}

      {issue && <p className="text-xs text-destructive">{t(`tunnel_issue_${issue}`)}</p>}
    </li>
  );
}

function ServerTarget({ id, tunnel, servers, disabled, onChange }: Pick<TunnelRowProps, "tunnel" | "servers" | "disabled" | "onChange"> & { id: string }) {
  const { t } = useTranslation("programs");
  const server = servers?.find((s) => s.name === tunnel.server);
  const ports = (server?.extraPorts ?? []).map((p) => portKey(p.protocol, p.port));
  const chosen = tunnel.port ? portKey(tunnel.protocol, tunnel.port) : "";
  const closed = !!server && !!chosen && !ports.includes(chosen);

  function pickPort(key: string) {
    const [port, protocol] = key.split("/");
    onChange({ port, protocol: protocol.toLowerCase() as FrpTunnel["protocol"] });
  }

  return (
    <div className="grid gap-3 sm:grid-cols-2">
      <div className="grid content-start gap-1.5">
        <Label htmlFor={`${id}-server`} className="text-xs">{t("target_server")}</Label>
        <ServerSelect
          id={`${id}-server`}
          servers={servers ?? []}
          value={tunnel.server}
          disabled={disabled || servers === null}
          onChange={(name) => onChange({ server: name, port: "" })}
        />
      </div>
      <div className="grid content-start gap-1.5">
        <Label htmlFor={`${id}-port`} className="text-xs">{t("tunnel_extra_port")}</Label>
        <Select value={chosen} disabled={disabled || !tunnel.server} onValueChange={pickPort}>
          <SelectTrigger id={`${id}-port`}><SelectValue placeholder={t("tunnel_extra_port_choose")} /></SelectTrigger>
          <SelectContent>
            {(chosen && !ports.includes(chosen) ? [chosen, ...ports] : ports).map((key) => (
              <SelectItem key={key} value={key}>{key}</SelectItem>
            ))}
          </SelectContent>
        </Select>
        {server && (closed || ports.length === 0) && (
          <p className="text-xs leading-relaxed text-amber-700 dark:text-amber-300">
            {t(closed ? "tunnel_extra_port_closed" : "tunnel_extra_port_none")}{" "}
            <Link to={`/servers/${server.name}/settings`} className="font-medium text-primary hover:underline">
              {t("tunnel_extra_port_open")}
            </Link>
          </p>
        )}
      </div>
    </div>
  );
}

function AddressTarget({ id, tunnel, issue, disabled, onChange }: Pick<TunnelRowProps, "tunnel" | "issue" | "disabled" | "onChange"> & { id: string }) {
  const { t } = useTranslation("programs");
  return (
    <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_9rem_7rem]">
      <div className="grid gap-1.5">
        <Label htmlFor={`${id}-address`} className="text-xs">{t("tunnel_address")}</Label>
        <Input
          id={`${id}-address`}
          placeholder="192.168.1.20"
          autoComplete="off"
          spellCheck={false}
          value={tunnel.address}
          disabled={disabled}
          onChange={(e) => onChange({ address: e.target.value })}
          aria-invalid={issue === "address" || undefined}
        />
      </div>
      <div className="grid gap-1.5">
        <Label htmlFor={`${id}-address-port`} className="text-xs">{t("tunnel_port")}</Label>
        <Input
          id={`${id}-address-port`}
          inputMode="numeric"
          autoComplete="off"
          value={tunnel.port}
          disabled={disabled}
          onChange={(e) => onChange({ port: e.target.value })}
          aria-invalid={issue === "port" || undefined}
        />
      </div>
      <div className="grid gap-1.5">
        <Label htmlFor={`${id}-protocol`} className="text-xs">{t("tunnel_protocol")}</Label>
        <Select value={tunnel.protocol} disabled={disabled} onValueChange={(v) => onChange({ protocol: v as FrpTunnel["protocol"] })}>
          <SelectTrigger id={`${id}-protocol`}><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="tcp">TCP</SelectItem>
            <SelectItem value="udp">UDP</SelectItem>
          </SelectContent>
        </Select>
      </div>
    </div>
  );
}
