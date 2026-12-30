import { useState, type SubmitEvent } from "react";
import { UserX } from "lucide-react";
import { useTranslation } from "react-i18next";
import { InlineConfirm } from "@/components/InlineConfirm";
import { MessageLine } from "@/components/MessageLine";
import { sourceLabel } from "@/components/players/accessLists.utils";
import { PlayerAvatar } from "@/components/players/PlayerAvatar";
import { ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import { useCapabilities } from "@/lib/features";
import { formatAbsolute } from "@/lib/format";
import { useAsync, useAsyncAction, useRefreshSignal } from "@/lib/hooks";
import type { PlayerBlacklistEntry } from "@/lib/types";

const MAX_REASON = 200;

// An upgraded database can hold this code in place of a typed reason.
const RECLAIM_REASON = "mojang_priority_reclaim";

function BlacklistRow({ entry, onRemoved }: { entry: PlayerBlacklistEntry; onRemoved: () => void }) {
  const { t, i18n } = useTranslation("admin");
  const [confirming, setConfirming] = useState(false);
  const { run, busy, message } = useAsyncAction();

  async function remove() {
    const removed = await run(async () => {
      await api.removePlayerBlacklist(entry.mc_uuid);
      return true;
    });
    if (removed) onRemoved();
  }

  return (
    <li className="space-y-2 px-3.5 py-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <PlayerAvatar uuid={entry.mc_uuid} className="h-9 w-9" />
        <div className="min-w-0 flex-1 space-y-1">
          <p className="text-sm font-medium">{entry.username || t("player_blacklist_unnamed")}</p>
          <code className="block break-all font-mono text-xs text-muted-foreground">{entry.mc_uuid}</code>
          <p className="wrap-break-word text-xs text-muted-foreground">
            {entry.reason === RECLAIM_REASON ? t("player_blacklist_reason_reclaim") : entry.reason}
            {" · "}
            {formatAbsolute(entry.blacklisted_at, i18n.language)}
          </p>
        </div>
        {!confirming && (
          <Button variant="outline" size="sm" onClick={() => setConfirming(true)}>{t("player_blacklist_remove")}</Button>
        )}
        <InlineConfirm
          open={confirming}
          confirming={busy}
          confirmVariant="default"
          confirmLabel={t("player_blacklist_remove")}
          cancelLabel={t("common:cancel")}
          onConfirm={() => void remove()}
          onCancel={() => setConfirming(false)}
          className="flex gap-2"
        />
      </div>
      {confirming && <p className="text-xs text-muted-foreground">{t("player_blacklist_remove_confirm")}</p>}
      {message && <MessageLine kind={message.kind} message={message.text} />}
    </li>
  );
}

function AddForm({ onAdded }: { onAdded: () => void }) {
  const { t } = useTranslation("admin");
  const sources = useAsync(() => api.linkSources(), []);
  const [picked, setPicked] = useState("");
  const [player, setPlayer] = useState("");
  const [reason, setReason] = useState("");
  const { run, busy, message, setMessage } = useAsyncAction();

  if (sources.loading && !sources.data) return <Loading />;
  if (sources.error) return <ErrorState error={sources.error} onRetry={sources.reload} />;

  const list = sources.data?.sources ?? [];
  const source = list.find((item) => item.tag === picked) ?? list[0];

  async function add(e: SubmitEvent) {
    e.preventDefault();
    if (!source) return;
    const saved = await run(() => api.addPlayerBlacklist({ source: source.tag, player: player.trim(), reason: reason.trim() }));
    if (!saved) return;
    setMessage({ kind: "success", text: t(saved.added ? "player_blacklist_added" : "player_blacklist_already") });
    setPlayer("");
    setReason("");
    onAdded();
  }

  return (
    <form onSubmit={add} className="space-y-4">
      <div className="grid gap-4 md:grid-cols-2">
        <FormField id="blacklist-source" label={t("player_blacklist_source")}>
          <Select value={source?.tag ?? ""} disabled={busy || !source} onValueChange={setPicked}>
            <SelectTrigger id="blacklist-source"><SelectValue /></SelectTrigger>
            <SelectContent>
              {list.map(({ tag }) => <SelectItem key={tag} value={tag}>{sourceLabel(tag, t)}</SelectItem>)}
            </SelectContent>
          </Select>
        </FormField>
        <FormField
          id="blacklist-player"
          label={t("player_blacklist_player")}
          hint={source?.lookup_available === false ? t("player_blacklist_uuid_only") : undefined}
        >
          <Input
            id="blacklist-player"
            value={player}
            disabled={busy}
            maxLength={64}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setPlayer(e.target.value)}
          />
        </FormField>
      </div>
      <FormField id="blacklist-reason" label={t("player_blacklist_reason")}>
        <Input id="blacklist-reason" value={reason} disabled={busy} maxLength={MAX_REASON} onChange={(e) => setReason(e.target.value)} />
      </FormField>
      {message && <MessageLine kind={message.kind} message={message.text} />}
      <Button type="submit" loading={busy} disabled={!source || !player.trim() || !reason.trim()}>{t("player_blacklist_add")}</Button>
    </form>
  );
}

export function PlayerBlacklistCard() {
  const { t } = useTranslation("admin");
  const { nano } = useCapabilities();
  const { data, loading, error, reload } = useAsync(() => api.getPlayerBlacklist(), []);
  useRefreshSignal(reload);
  const entries = data?.entries ?? [];

  function renderEntries() {
    if (loading && !data) return <Loading />;
    if (error) return <ErrorState error={error} onRetry={reload} />;
    if (entries.length === 0) return <p className="text-sm text-muted-foreground">{t("player_blacklist_empty")}</p>;
    return (
      <ul className="max-h-96 divide-y divide-border overflow-y-auto rounded-md border border-border">
        {entries.map((entry) => <BlacklistRow key={entry.mc_uuid} entry={entry} onRemoved={reload} />)}
      </ul>
    );
  }

  return (
    <Card>
      <CardHeader layout="row" className="justify-start gap-3">
        <span className="shrink-0 text-primary"><UserX className="h-4 w-4" aria-hidden="true" /></span>
        <CardTitle>{t("player_blacklist_title")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-6">
        <p className="text-sm leading-relaxed text-muted-foreground">
          {t(nano ? "player_blacklist_desc_nano" : "player_blacklist_desc")}
        </p>
        {renderEntries()}
        <AddForm onAdded={reload} />
      </CardContent>
    </Card>
  );
}
