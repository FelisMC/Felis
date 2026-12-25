import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { MessageLine } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { isDistributedConfig } from "@/lib/capabilities";
import { useAsync, useConfig, usePolling } from "@/lib/hooks";

/** WorldLostConfirm lets the platform Owner finish a pending deletion whose world is on a lost node. */
export function WorldLostConfirm({
  name,
  nodeName,
  confirmed,
  onChanged,
}: {
  name: string;
  nodeName: string;
  confirmed: boolean;
  onChanged: () => void;
}) {
  const { t } = useTranslation("servers");
  const distributed = isDistributedConfig(useConfig());
  const nodes = useAsync(() => (distributed ? api.nodes() : Promise.resolve([])), [distributed]);
  usePolling(nodes.reload, distributed ? 30_000 : null);
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [sent, setSent] = useState(false);
  const lost = nodes.data?.some((node) => node.name === nodeName && !node.ready);

  function change(next: boolean) {
    setOpen(next);
    if (!next) setTyped("");
  }

  async function confirm() {
    await api.retireServer(name, { confirm: name, delete: true, world_lost: true });
    setSent(true);
    onChanged();
  }

  return (
    <>
      {lost && !confirmed && (
        <div className="space-y-2 pt-2">
          <p className="font-medium text-foreground">{t("world_lost_title")}</p>
          {sent ? (
            <MessageLine kind="success" message={t("world_lost_confirmed")} />
          ) : (
            <>
              <p className="text-muted-foreground">{t("world_lost_hint")}</p>
              <Button size="sm" variant="destructive" onClick={() => change(true)}>{t("world_lost_confirm")}</Button>
            </>
          )}
        </div>
      )}
      <ConfirmDialog
        open={open}
        onOpenChange={change}
        title={t("world_lost_title")}
        description={t("world_lost_body")}
        confirmLabel={t("world_lost_confirm")}
        confirmDisabled={typed.trim() !== name}
        onConfirm={confirm}
      >
        <div className="space-y-2">
          <Label htmlFor="world-lost-confirm">
            {t("retire_confirm_label")} <code className="rounded bg-muted px-1 font-mono text-xs">{name}</code>
          </Label>
          <Input
            id="world-lost-confirm"
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            autoComplete="off"
            spellCheck={false}
            className="font-mono"
          />
        </div>
      </ConfirmDialog>
    </>
  );
}
