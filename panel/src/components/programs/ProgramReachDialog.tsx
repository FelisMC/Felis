import { useState } from "react";
import { X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { InlineError } from "@/components/MessageLine";
import { ServerSelect } from "@/components/ServerSelect";
import { useToast } from "@/components/Toaster";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { SettingToggleRow } from "@/components/ui/form-field";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api, humanizeError } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import type { ProgramSpec } from "@/lib/types";
import { MAX_REACH_TARGETS, networkShape } from "./program.utils";
import { reachableServers } from "./reachableServers";

interface Props {
  name: string;
  program: ProgramSpec;
  /** Administrators also open the game entry and private networks. */
  staff: boolean;
  onUpdated: () => void;
}

/** ProgramReachDialog picks what a program may connect to besides the internet. */
export function ProgramReachDialog(props: Props) {
  const { t } = useTranslation("programs");
  const [open, setOpen] = useState(false);
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" className="shrink-0">{t("change")}</Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("reach_title")}</DialogTitle>
          <DialogDescription>{t("reach_desc")}</DialogDescription>
        </DialogHeader>
        {open && <ReachForm {...props} onClose={() => setOpen(false)} />}
      </DialogContent>
    </Dialog>
  );
}

function ReachForm({ name, program, staff, onUpdated, onClose }: Props & { onClose: () => void }) {
  const { t } = useTranslation(["programs", "servers"]);
  const toast = useToast();
  const [gameEntry, setGameEntry] = useState(!!program.reach?.gameEntry);
  const [chosen, setChosen] = useState(program.reach?.servers ?? []);
  const [networks, setNetworks] = useState((program.reach?.cidrs ?? []).join("\n"));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const servers = useAsync(() => reachableServers(staff), [staff]);

  const cidrs = networks.split(/[\s,]+/).filter(Boolean);
  const networksInvalid = cidrs.length > MAX_REACH_TARGETS || !cidrs.every(networkShape);
  const labelOf = (server: string) => servers.data?.find((s) => s.name === server)?.displayName || server;

  async function save() {
    setSaving(true);
    setError(null);
    try {
      await api.patchProgram(name, { reach: { gameEntry, servers: chosen, cidrs } });
      toast.success(t("reach_saved"));
      onUpdated();
      onClose();
    } catch (e) {
      setError(humanizeError(e));
      setSaving(false);
    }
  }

  return (
    <>
      <fieldset disabled={saving} className="grid min-w-0 gap-5">
        {program.kind === "frpc" && <Callout>{t("reach_frpc_note")}</Callout>}
        {staff && (
          <SettingToggleRow
            id="reach-game"
            label={t("reach_game_entry")}
            hint={t("reach_game_entry_hint")}
            control={<Switch id="reach-game" checked={gameEntry} onCheckedChange={setGameEntry} />}
          />
        )}
        <div className="grid gap-2">
          <Label htmlFor="reach-server">{t("reach_servers")}</Label>
          {chosen.length > 0 && (
            <ul className="flex flex-wrap gap-1.5">
              {chosen.map((server) => (
                <li key={server} className="inline-flex max-w-full items-center gap-1 rounded-full border border-border bg-muted/50 py-0.5 pl-2.5 pr-1 text-xs">
                  <span className="truncate">{labelOf(server)}</span>
                  <button
                    type="button"
                    aria-label={t("reach_server_remove", { server: labelOf(server) })}
                    onClick={() => setChosen(chosen.filter((other) => other !== server))}
                    className="shrink-0 rounded-full p-0.5 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </li>
              ))}
            </ul>
          )}
          <ServerSelect
            id="reach-server"
            servers={(servers.data ?? []).filter((s) => !chosen.includes(s.name))}
            value=""
            none={t("reach_server_add")}
            disabled={saving || !servers.data || chosen.length >= MAX_REACH_TARGETS}
            onChange={(server) => { if (server) setChosen([...chosen, server]); }}
          />
          <p className="text-xs leading-relaxed text-muted-foreground">{t("reach_servers_hint")}</p>
          <InlineError message={servers.error ? humanizeError(servers.error) : null} />
        </div>
        {staff && (
          <div className="grid gap-2">
            <Label htmlFor="reach-networks">{t("reach_networks")}</Label>
            <Textarea
              id="reach-networks"
              rows={3}
              className="font-mono text-base sm:text-sm"
              placeholder={"192.168.1.20\n10.0.0.0/24"}
              spellCheck={false}
              value={networks}
              onChange={(e) => setNetworks(e.target.value)}
              aria-invalid={networksInvalid || undefined}
              aria-describedby="reach-networks-hint"
            />
            <p id="reach-networks-hint" className={networksInvalid ? "text-xs text-destructive" : "text-xs leading-relaxed text-muted-foreground"}>
              {t(networksInvalid ? "reach_networks_invalid" : "reach_networks_hint", { max: MAX_REACH_TARGETS })}
            </p>
          </div>
        )}
        <InlineError message={error} />
      </fieldset>
      <ConfirmFooter
        onCancel={onClose}
        onConfirm={() => void save()}
        disabled={networksInvalid}
        loading={saving}
        cancelLabel={t("servers:create_server_cancel")}
        confirmLabel={t("save")}
        confirmVariant="default"
      />
    </>
  );
}
