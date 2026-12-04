import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { Loader2, Route, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { MessageLine } from "@/components/MessageLine";
import { isReauthCancelled, useReauth } from "@/components/ReauthDialog";
import { api, humanizeError } from "@/lib/api";
import { entryComponentsHintKey, entryWaitingHintKey, SystemSpace } from "@/lib/capabilities";
import { EntryModes, OfflineActions } from "@/lib/domain";
import { useCapabilities, useFeatures } from "@/lib/features";
import { useAsync, useRefreshSignal, useUnsavedGuard } from "@/lib/hooks";
import type { EntryPolicySettings } from "@/lib/types";
import { EntryModeSelector } from "./entry/EntryModeSelector";
import {
  applyLobbyAvailability,
  defaultServerHintKey,
  INITIAL_ENTRY_POLICY,
  OFFLINE_ACTIONS,
} from "./entry/playerEntry.utils";

export function PlayerEntrySettings({
  onSaved,
  onOpenGeneral,
}: {
  onSaved?: () => void;
  onOpenGeneral?: () => void;
} = {}) {
  const { t } = useTranslation("admin");
  const { reload: reloadFeatures } = useFeatures();
  const caps = useCapabilities();
  const query = useAsync(api.getEntryPolicy, []);
  const fleet = useAsync(api.fleet, []);
  const reauth = useReauth();
  const lobbyInstalled = caps.lobbyInstalled;
  const [draft, setDraft] = useState(INITIAL_ENTRY_POLICY);
  const [saved, setSaved] = useState<EntryPolicySettings | null>(null);
  const [saving, setSaving] = useState(false);
  const [message, setMessage] = useState<{ kind: "success" | "error"; text: string } | null>(null);
  const effectiveNoLobby = !lobbyInstalled || !draft.useLobby;
  const dirty = saved !== null && JSON.stringify(draft) !== JSON.stringify(saved);

  useUnsavedGuard(dirty);
  useRefreshSignal(query.reload, dirty);
  useRefreshSignal(fleet.reload);

  useEffect(() => {
    if (!query.data) return;
    const loaded = { ...query.data, useLobby: query.data.useLobby ?? lobbyInstalled };
    setSaved(loaded);
    setDraft(loaded);
  }, [query.data, lobbyInstalled]);

  const prevCapLobby = useRef(caps.lobbyEnabled);
  useEffect(() => {
    if (prevCapLobby.current === caps.lobbyEnabled) return;
    prevCapLobby.current = caps.lobbyEnabled;
    if (!saved || !caps.loaded) return;
    setDraft((prev) => applyLobbyAvailability(prev, caps.lobbyEnabled));
  }, [caps.loaded, caps.lobbyEnabled, saved]);

  const busy = query.loading || saving || !saved;
  const servers = (fleet.data ?? []).filter(
    (server) => !server.system && server.name !== SystemSpace.Login && server.name !== SystemSpace.Lobby,
  );
  const valid =
    (draft.mode !== EntryModes.Direct || !!draft.defaultServer) &&
    (draft.offlineAction !== OfflineActions.Fallback ||
      (!!draft.fallbackServer && draft.fallbackServer !== draft.defaultServer));

  function change(update: Partial<EntryPolicySettings>) {
    setDraft((value) => ({ ...value, ...update }));
    setMessage(null);
  }

  function serverSelect(field: "defaultServer" | "fallbackServer", optional = false) {
    const value = draft[field];
    return (
      <Select
        value={value || "__unset__"}
        disabled={busy || fleet.loading || !!fleet.error}
        onValueChange={(name) => change({ [field]: name === "__unset__" ? "" : name })}
      >
        <SelectTrigger id={`entry-${field}`}>
          <SelectValue placeholder={t("entry_select_server")} />
        </SelectTrigger>
        <SelectContent>
          {optional && <SelectItem value="__unset__">{t("entry_no_default")}</SelectItem>}
          {!optional && !value && <SelectItem value="__unset__" disabled>{t("entry_select_server")}</SelectItem>}
          {value && !servers.some((server) => server.name === value) && <SelectItem value={value}>{value}</SelectItem>}
          {servers.map((server) => (
            <SelectItem key={server.name} value={server.name}>
              {server.displayName || server.name} · {server.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    );
  }

  async function save() {
    if (busy || !dirty || !valid) return;
    setSaving(true);
    setMessage(null);
    try {
      const policy = await reauth.guard(() => api.setEntryPolicy(draft));
      setSaved(policy);
      setDraft(policy);
      void reloadFeatures();
      onSaved?.();
      setMessage({ kind: "success", text: t("entry_saved") });
    } catch (error) {
      if (!isReauthCancelled(error)) setMessage({ kind: "error", text: humanizeError(error) });
    } finally {
      setSaving(false);
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Route className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("entry_title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-6" aria-busy={query.loading}>
        <p className="text-sm text-muted-foreground">{t("entry_description")}</p>
        {query.loading && (
          <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {t("platform_loading")}
          </p>
        )}
        {lobbyInstalled && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border px-4 py-3">
            <div className="space-y-1">
              <div className="flex items-center gap-2">
                <span className="text-sm font-medium text-foreground">{t("features_lobby_label")}</span>
                <Badge variant={draft.useLobby ? "default" : "muted"}>
                  {t(draft.useLobby ? "entry_lobby_status_enabled" : "entry_lobby_status_disabled")}
                </Badge>
              </div>
              <p className="text-xs leading-relaxed text-muted-foreground">{t("entry_lobby_readonly_hint")}</p>
            </div>
            {onOpenGeneral ? (
              <Button type="button" variant="outline" size="sm" onClick={onOpenGeneral}>
                {t("entry_lobby_manage_in_general")}
              </Button>
            ) : (
              <Button asChild variant="outline" size="sm">
                <Link to="/admin/platform?tab=general">{t("entry_lobby_manage_in_general")}</Link>
              </Button>
            )}
          </div>
        )}

        <EntryModeSelector draft={draft} effectiveNoLobby={effectiveNoLobby} busy={busy} onModeChange={change} />

        <div className="grid gap-6 md:grid-cols-2">
          {draft.mode !== EntryModes.Lobby && (
            <div className="space-y-2">
              <Label htmlFor="entry-defaultServer">
                {t(draft.mode === EntryModes.Direct ? "entry_main" : "entry_default")}
              </Label>
              {serverSelect("defaultServer", draft.mode === EntryModes.Domain)}
              <p className="text-xs leading-relaxed text-muted-foreground">
                {t(defaultServerHintKey(draft.mode, effectiveNoLobby))}
              </p>
            </div>
          )}
          <div className="space-y-2">
            <Label htmlFor="entry-offline">{t("entry_offline")}</Label>
            <Select
              value={draft.offlineAction}
              disabled={busy}
              onValueChange={(value) => {
                const offlineAction = value as EntryPolicySettings["offlineAction"];
                change({
                  offlineAction,
                  ...(offlineAction !== OfflineActions.Fallback ? { fallbackServer: "" } : {}),
                });
              }}
            >
              <SelectTrigger id="entry-offline">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {OFFLINE_ACTIONS.map((action) => (
                  <SelectItem key={action} value={action}>{t(`entry_${action}`)}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          {draft.offlineAction === OfflineActions.Fallback && (
            <div className="space-y-2">
              <Label htmlFor="entry-fallbackServer">{t("entry_fallback_server")}</Label>
              {serverSelect("fallbackServer")}
            </div>
          )}
          {draft.offlineAction === OfflineActions.Wake && (
            <div className="space-y-2">
              <Label htmlFor="entry-waiting">{t("entry_waiting")}</Label>
              <Select
                value={draft.waitingSpace}
                disabled={busy || draft.requireAccountLink || effectiveNoLobby}
                onValueChange={(value) => change({ waitingSpace: value as EntryPolicySettings["waitingSpace"] })}
              >
                <SelectTrigger id="entry-waiting">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value={SystemSpace.Login}>{t("entry_wait_login")}</SelectItem>
                  {!effectiveNoLobby && <SelectItem value={SystemSpace.Lobby}>{t("entry_lobby")}</SelectItem>}
                </SelectContent>
              </Select>
              <p className="text-xs leading-relaxed text-muted-foreground">
                {t(entryWaitingHintKey({ requireAccountLink: draft.requireAccountLink, lobbyInstalled, useLobby: draft.useLobby }))}
              </p>
            </div>
          )}
        </div>
        <div className="flex items-start justify-between gap-4 border-t border-border pt-5">
          <div className="space-y-1">
            <Label htmlFor="entry-link">{t("entry_link")}</Label>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("entry_link_hint")}</p>
          </div>
          <Switch
            id="entry-link"
            checked={draft.requireAccountLink}
            disabled={busy}
            onCheckedChange={(checked) => {
              const waitingSpace = effectiveNoLobby ? SystemSpace.Login : SystemSpace.Lobby;
              change({
                requireAccountLink: checked,
                ...(checked ? { waitingSpace } : {}),
              });
            }}
          />
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">
          {t(entryComponentsHintKey({ lobbyInstalled, useLobby: draft.useLobby }))}{" "}
          <Link className="font-medium text-primary hover:underline" to="/admin/lobby">
            {t(effectiveNoLobby ? "entry_manage_login_space" : "entry_manage_spaces")}
          </Link>
        </p>
        {query.error != null && <MessageLine kind="error" message={humanizeError(query.error)} />}
        {fleet.error != null && <MessageLine kind="error" message={humanizeError(fleet.error)} />}
        {message && <MessageLine kind={message.kind} message={message.text} />}
      </CardContent>
      <CardFooter>
        <p className="text-xs text-muted-foreground">{t("entry_scope")}</p>
        <div className="flex gap-2">
          {dirty && (
            <Button
              variant="outline"
              disabled={saving}
              onClick={() => {
                if (saved) setDraft(saved);
                setMessage(null);
              }}
            >
              {t("platform_discard")}
            </Button>
          )}
          <Button disabled={busy || !dirty || !valid} onClick={() => void save()}>
            {saving ? <Loader2 className="animate-spin" /> : <Save />}
            {t("entry_save")}
          </Button>
        </div>
      </CardFooter>
      {reauth.dialog}
    </Card>
  );
}
