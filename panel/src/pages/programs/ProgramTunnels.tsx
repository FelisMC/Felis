import { useCallback, useRef, useState } from "react";
import { Plus, RotateCcw, Waypoints } from "lucide-react";
import { useTranslation } from "react-i18next";
import { FilesUnavailable } from "@/components/files/FilesUnavailable";
import { InlineError } from "@/components/MessageLine";
import {
  frpDraft,
  frpDraftValid,
  frpRequest,
  MAX_FRP_TOKEN,
  MAX_TUNNELS,
  MAX_TUNNEL_NAME,
  newTunnel,
  tunnelIssue,
  type TunnelDraft,
  type TunnelServer,
} from "@/components/programs/frp.utils";
import { FrpServerFields } from "@/components/programs/FrpServerFields";
import { TunnelRow } from "@/components/programs/TunnelRow";
import { SettingsCard } from "@/components/SettingsCard";
import { TabHeader } from "@/components/TabHeader";
import { useToast } from "@/components/Toaster";
import { Button } from "@/components/ui/button";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useSettingsDraft } from "@/lib/hooks";
import { useServer } from "@/pages/ServerLayout";

/** tunnelServers lists everything of the platform with a name a tunnel can use, except the system servers and the program itself. */
async function tunnelServers(self: string): Promise<TunnelServer[]> {
  const [servers, programs] = await Promise.all([api.fleet(), api.listPrograms()]);
  return [
    ...servers.filter((s) => !s.system).map((s) => ({ ...s, isProgram: false })),
    ...programs.filter((p) => p.name !== self).map((p) => ({ ...p, isProgram: true })),
  ];
}

/** ProgramTunnels edits which ports of the frp server lead where. */
export function ProgramTunnels() {
  const { name, data, reload } = useServer();
  const { t } = useTranslation("programs");
  const running = data.phase === "Running" && data.desiredState === "Running";
  return (
    <div className="space-y-4">
      <TabHeader description={t("tunnels_desc")} />
      {running || data.phase === "Stopped" ? (
        <TunnelsCard key={name} running={running} />
      ) : (
        <FilesUnavailable name={name} status={data} onChanged={reload} />
      )}
    </div>
  );
}

function TunnelsCard({ running }: { running: boolean }) {
  const { name, reload } = useServer();
  const { t } = useTranslation("programs");
  const toast = useToast();
  const load = useCallback(() => api.readFrp(name), [name]);
  const form = useSettingsDraft(load, frpDraft);
  const { saved, draft, disabled, edit } = form;
  const servers = useAsync(() => tunnelServers(name), [name]);
  const [restartDue, setRestartDue] = useState(false);
  const [restarting, setRestarting] = useState(false);
  const added = useRef(0);
  const tunnels = draft?.tunnels ?? [];

  function editTunnel(id: string, change: Partial<TunnelDraft>) {
    edit({ tunnels: tunnels.map((tunnel) => (tunnel.id === id ? { ...tunnel, ...change } : tunnel)) });
  }

  function addTunnel() {
    added.current += 1;
    edit({ tunnels: [...tunnels, newTunnel(`new-${added.current}`, name, tunnels)] });
  }

  async function save() {
    const next = await form.save((edited, { revision }) => api.writeFrp(name, frpRequest(edited, revision)), t("tunnels_saved"));
    if (!next) return;
    setRestartDue(running);
    reload();
  }

  async function restartNow() {
    setRestarting(true);
    try {
      await api.restart(name);
      setRestartDue(false);
      reload();
    } catch (e) {
      toast.error(humanizeError(e));
    } finally {
      setRestarting(false);
    }
  }

  function footnote(): string {
    if (!running) return t("tunnels_footnote");
    return t(restartDue ? "tunnels_restart_due" : "tunnels_footnote_running");
  }

  return (
    <SettingsCard
      icon={Waypoints}
      title={t("tunnels")}
      loadingText={t("tunnels_loading")}
      form={form}
      valid={!!draft && frpDraftValid(draft)}
      footnote={footnote()}
      saveLabel={t("tunnels_save")}
      onSave={() => void save()}
      action={
        restartDue && running && !form.dirty && (
          <Button variant="outline" loading={restarting} onClick={() => void restartNow()}>
            {!restarting && <RotateCcw />}
            {t("tunnels_restart")}
          </Button>
        )
      }
      contentClassName="space-y-5"
    >
      {draft && saved && (
        <>
          <FrpServerFields
            idPrefix="frp"
            serverAddr={draft.serverAddr}
            serverPort={draft.serverPort}
            disabled={disabled}
            onAddrChange={(serverAddr) => edit({ serverAddr })}
            onPortChange={(serverPort) => edit({ serverPort })}
          />
          <div className="grid gap-4 sm:grid-cols-2">
            <TokenField stored={saved.tokenSet} token={draft.token} disabled={disabled} onChange={(token) => edit({ token })} />
            <FormField id="frp-user" label={t("frp_user")} hint={t("frp_user_hint")}>
              <Input
                id="frp-user"
                autoComplete="off"
                maxLength={MAX_TUNNEL_NAME}
                value={draft.user}
                disabled={disabled}
                onChange={(e) => edit({ user: e.target.value })}
              />
            </FormField>
          </div>

          <section aria-label={t("tunnels_list")} className="space-y-3 border-t border-border pt-5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-sm font-medium">{t("tunnels_list")}</h3>
              <Button type="button" size="sm" variant="outline" disabled={disabled || tunnels.length >= MAX_TUNNELS} onClick={addTunnel}>
                <Plus className="h-4 w-4" />
                {t("tunnel_add")}
              </Button>
            </div>
            {servers.error != null && <InlineError message={t("tunnels_servers_failed", { reason: humanizeError(servers.error) })} />}
            {tunnels.length === 0 ? (
              <p className="rounded-lg border border-dashed border-border px-4 py-6 text-center text-sm text-muted-foreground">
                {t("tunnels_empty")}
              </p>
            ) : (
              <ul className="grid gap-3">
                {tunnels.map((tunnel) => (
                  <TunnelRow
                    key={tunnel.id}
                    tunnel={tunnel}
                    issue={tunnelIssue(tunnel, tunnels)}
                    servers={servers.data}
                    disabled={disabled}
                    onChange={(change) => editTunnel(tunnel.id, change)}
                    onRemove={() => edit({ tunnels: tunnels.filter((other) => other.id !== tunnel.id) })}
                  />
                ))}
              </ul>
            )}
            {saved.otherProxies.length > 0 && (
              <p className="text-xs leading-relaxed text-muted-foreground">
                {t("tunnels_other", { names: saved.otherProxies.join(t("list_separator")) })}
              </p>
            )}
          </section>
        </>
      )}
    </SettingsCard>
  );
}

function TokenField({ stored, token, disabled, onChange }: {
  stored: boolean;
  /** null keeps the stored token, and empty removes it. */
  token: string | null;
  disabled: boolean;
  onChange: (token: string | null) => void;
}) {
  const { t } = useTranslation("programs");
  const removing = stored && token === "";
  return (
    <FormField id="frp-token" label={t("frp_token")} hint={t(removing ? "frp_token_removing" : "frp_token_hint")}>
      <div className="flex items-center gap-2">
        <Input
          id="frp-token"
          type="password"
          autoComplete="new-password"
          maxLength={MAX_FRP_TOKEN}
          placeholder={stored && !removing ? t("frp_token_kept") : ""}
          value={token ?? ""}
          disabled={disabled || removing}
          onChange={(e) => onChange(e.target.value || null)}
        />
        {stored && (
          <Button type="button" variant="outline" size="sm" disabled={disabled} onClick={() => onChange(removing ? null : "")}>
            {t(removing ? "frp_token_keep" : "frp_token_remove")}
          </Button>
        )}
      </div>
    </FormField>
  );
}
