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
import {
  MAX_TUNNEL_NAME,
  TUNNEL_TARGETS,
  type TunnelDraft,
  type TunnelIssue,
  type TunnelServer,
  type TunnelTarget,
  unfitPort,
} from "./frp.utils";

interface TunnelRowProps {
  tunnel: TunnelDraft;
  issue: TunnelIssue | null;
  /** null while the servers are unknown. */
  servers: TunnelServer[] | null;
  disabled: boolean;
  onChange: (change: Partial<TunnelDraft>) => void;
  onRemove: () => void;
}

export function TunnelRow({ tunnel, issue, servers, disabled, onChange, onRemove }: TunnelRowProps) {
  const { t } = useTranslation("programs");
  const id = useId();

  function changeTarget(target: TunnelTarget) {
    onChange({ target, host: "", port: "", ...(target === "game" && { protocol: "tcp" }) });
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
              {TUNNEL_TARGETS.map((target) => <SelectItem key={target} value={target}>{t(`target_${target}`)}</SelectItem>)}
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

      {tunnel.target === "game" ? (
        <p className="text-xs leading-relaxed text-muted-foreground">{t("target_game_hint")}</p>
      ) : (
        <TunnelEnd id={id} tunnel={tunnel} issue={issue} servers={servers} disabled={disabled} onChange={onChange} />
      )}

      {issue && <p className="text-xs text-destructive">{t(`tunnel_issue_${issue}`)}</p>}
    </li>
  );
}

/** TunnelEnd edits the host, the port and the protocol of a tunnel that does not lead to the game entry. */
function TunnelEnd({ id, tunnel, issue, servers, disabled, onChange }: Omit<TunnelRowProps, "onRemove"> & { id: string }) {
  const { t } = useTranslation("programs");
  const toServer = tunnel.target === "server";
  const server = toServer ? servers?.find((s) => s.name === tunnel.host) : undefined;
  const unfit = unfitPort(tunnel, server);
  return (
    <>
      <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_9rem_7rem]">
        <div className="grid gap-1.5">
          <Label htmlFor={`${id}-host`} className="text-xs">{t(toServer ? "target_server" : "tunnel_address")}</Label>
          {toServer ? (
            <ServerSelect
              id={`${id}-host`}
              servers={servers ?? []}
              value={tunnel.host}
              disabled={disabled || servers === null}
              onChange={(host) => onChange({ host })}
            />
          ) : (
            <Input
              id={`${id}-host`}
              placeholder="192.168.1.20"
              autoComplete="off"
              spellCheck={false}
              value={tunnel.host}
              disabled={disabled}
              onChange={(e) => onChange({ host: e.target.value })}
              aria-invalid={issue === "address" || undefined}
            />
          )}
        </div>
        <div className="grid gap-1.5">
          <Label htmlFor={`${id}-port`} className="text-xs">{t("tunnel_port")}</Label>
          <Input
            id={`${id}-port`}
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
      {server && unfit && (
        <p className="text-xs leading-relaxed text-amber-700 dark:text-amber-300">
          {t(`tunnel_unfit_${unfit}`)}{" "}
          {unfit === "extra" && (
            <Link to={`/servers/${server.name}/settings`} className="font-medium text-primary hover:underline">
              {t("tunnel_open_settings")}
            </Link>
          )}
        </p>
      )}
    </>
  );
}
