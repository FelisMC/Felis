import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { NodeControlRequest } from "@/lib/types";

const IP_HINT_KEYS: Partial<Record<NodeControlRequest["action"], string>> = {
  enable: "node_control_enable_ip_hint",
  "join-controller": "node_control_controller_ip_hint",
};

interface NodeControlFieldsProps {
  distributed: boolean | null;
  controllerHA: boolean;
  available: boolean;
  busy: boolean;
  action: NodeControlRequest["action"];
  needsNode: boolean;
  needsIP: boolean;
  ha: boolean;
  name: string;
  ssh: string;
  ip: string;
  peers: string;
  vip: string;
  vipInterface: string;
  vrid: string;
  onActionChange: (next: NodeControlRequest["action"]) => void;
  onNameChange: (next: string) => void;
  onSSHChange: (next: string) => void;
  onIPChange: (next: string) => void;
  onPeersChange: (next: string) => void;
  onVipChange: (next: string) => void;
  onVipInterfaceChange: (next: string) => void;
  onVridChange: (next: string) => void;
}

export function NodeControlFields({
  distributed,
  controllerHA,
  available,
  busy,
  action,
  needsNode,
  needsIP,
  ha,
  name,
  ssh,
  ip,
  peers,
  vip,
  vipInterface,
  vrid,
  onActionChange,
  onNameChange,
  onSSHChange,
  onIPChange,
  onPeersChange,
  onVipChange,
  onVipInterfaceChange,
  onVridChange,
}: NodeControlFieldsProps) {
  const { t } = useTranslation("admin");
  const ipHint = IP_HINT_KEYS[action] ?? "node_control_ip_hint";

  return (
    <>
      <div className="grid gap-5 md:grid-cols-2">
        {distributed === true && (
          <div className="space-y-2">
            <Label htmlFor="node-action">{t("node_control_action")}</Label>
            <Select
              value={action}
              disabled={!available || busy}
              onValueChange={(value) => onActionChange(value as NodeControlRequest["action"])}
            >
              <SelectTrigger id="node-action">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="join">{t("node_control_join")}</SelectItem>
                <SelectItem value="approve">{t("node_control_approve")}</SelectItem>
                <SelectItem value="upgrade">{t("node_control_upgrade")}</SelectItem>
                {controllerHA ? (
                  <SelectItem value="join-controller">{t("node_control_join-controller")}</SelectItem>
                ) : (
                  <SelectItem value="enable-ha">{t("node_control_enable-ha")}</SelectItem>
                )}
              </SelectContent>
            </Select>
          </div>
        )}
        {needsNode && (
          <>
            <div className="space-y-2">
              <Label htmlFor="node-name">{t("node_control_name")}</Label>
              <Input
                id="node-name"
                value={name}
                disabled={!available || busy}
                onChange={(e) => onNameChange(e.target.value)}
                placeholder={action === "join-controller" ? "controller-02" : "worker-01"}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="node-ssh">{t("node_control_ssh")}</Label>
              <Input
                id="node-ssh"
                value={ssh}
                disabled={!available || busy}
                onChange={(e) => onSSHChange(e.target.value)}
                placeholder="root@192.168.1.20"
              />
              <p className="text-xs text-muted-foreground">{t("node_control_ssh_hint")}</p>
            </div>
          </>
        )}
        {needsIP && (
          <>
            <div className="space-y-2">
              <Label htmlFor="node-ip">{t("node_control_ip")}</Label>
              <Input
                id="node-ip"
                value={ip}
                disabled={!available || busy}
                onChange={(e) => onIPChange(e.target.value)}
                placeholder="192.168.1.20"
              />
              <p className="text-xs text-muted-foreground">{t(ipHint)}</p>
            </div>
            <div className="space-y-2 md:col-span-2">
              <Label htmlFor="node-peers">{t("node_control_peers")}</Label>
              <Input
                id="node-peers"
                value={peers}
                disabled={!available || busy}
                onChange={(e) => onPeersChange(e.target.value)}
                placeholder="192.168.1.21/32, 192.168.1.22/32"
              />
              <p className="text-xs text-muted-foreground">{t("node_control_peers_hint")}</p>
            </div>
          </>
        )}
      </div>

      {action === "enable-ha" && (
        <div className="grid gap-5 md:grid-cols-3">
          <div className="space-y-2">
            <Label htmlFor="node-vip">{t("node_control_vip")}</Label>
            <Input
              id="node-vip"
              value={vip}
              disabled={!available || busy}
              onChange={(e) => onVipChange(e.target.value)}
              placeholder="192.168.1.50"
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="node-vip-interface">{t("node_control_vip_interface")}</Label>
            <Input
              id="node-vip-interface"
              value={vipInterface}
              disabled={!available || busy || !vip.trim()}
              onChange={(e) => onVipInterfaceChange(e.target.value)}
              placeholder="eth0"
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="node-vrid">{t("node_control_vrid")}</Label>
            <Input
              id="node-vrid"
              type="number"
              min={1}
              max={255}
              value={vrid}
              disabled={!available || busy || !vip.trim()}
              onChange={(e) => onVridChange(e.target.value)}
              placeholder="51"
            />
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground md:col-span-3">
            {t("node_control_vip_hint")}
          </p>
        </div>
      )}

      {ha && <p className="text-sm leading-relaxed text-muted-foreground">{t("node_control_ha_hint")}</p>}
    </>
  );
}
