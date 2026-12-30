import { useState, type SubmitEvent } from "react";
import { Link, Unlink } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { InlineError } from "@/components/MessageLine";
import { sourceLabel as configuredSourceLabel } from "@/components/players/accessLists.utils";
import { PlayerAvatar } from "@/components/players/PlayerAvatar";
import { ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import { formatAbsolute } from "@/lib/format";
import { useAsync, useAsyncAction } from "@/lib/hooks";
import type { UserDetail } from "@/lib/types";

function AddLinkForm({ userId, onLinked }: { userId: string; onLinked: () => void }) {
  const { t } = useTranslation("admin");
  const sources = useAsync(() => api.linkSources(), []);
  const [picked, setPicked] = useState("");
  const [player, setPlayer] = useState("");
  const { run, busy, message } = useAsyncAction();

  if (sources.loading && !sources.data) return <Loading />;
  if (sources.error) return <ErrorState error={sources.error} onRetry={sources.reload} />;

  const list = sources.data?.sources ?? [];
  const source = list.find((item) => item.tag === picked) ?? list[0];

  async function link(e: SubmitEvent) {
    e.preventDefault();
    if (!source || !player.trim()) return;
    const linked = await run(() => api.linkAccount(userId, source.tag, player.trim()));
    if (linked) onLinked();
  }

  return (
    <form onSubmit={link} className="space-y-3 rounded-md border border-border/50 bg-muted/20 p-3">
      <div className="flex gap-2">
        <FormField
          id="user-detail-player"
          label={t("users_link_player")}
          hint={source?.lookup_available === false ? t("player_blacklist_uuid_only") : undefined}
          className="flex-1"
        >
          <Input
            id="user-detail-player"
            value={player}
            disabled={busy}
            maxLength={64}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setPlayer(e.target.value)}
          />
        </FormField>
        <FormField id="user-detail-link-source" label={t("users_link_source")} className="w-32">
          <Select value={source?.tag ?? ""} disabled={busy || !source} onValueChange={setPicked}>
            <SelectTrigger id="user-detail-link-source"><SelectValue /></SelectTrigger>
            <SelectContent>
              {list.map(({ tag }) => <SelectItem key={tag} value={tag}>{configuredSourceLabel(tag, t)}</SelectItem>)}
            </SelectContent>
          </Select>
        </FormField>
      </div>
      <InlineError message={message?.text ?? null} className="text-xs" />
      <Button type="submit" loading={busy} disabled={!source || !player.trim()}>
        {!busy && <Link />}
        {t("users_link_confirm")}
      </Button>
    </form>
  );
}

export function LinkedAccountsCard({ user, onChanged }: { user: UserDetail; onChanged: () => void }) {
  const { t, i18n } = useTranslation("admin");
  const sourceLabel = (source: string) =>
    source === "mojang" || source === "thirdparty" ? t(`users_link_source_${source}`) : source;
  const accounts = user.linked_accounts ?? [];
  const [pendingUnlink, setPendingUnlink] = useState<string | null>(null);
  const [showAdd, setShowAdd] = useState(false);

  async function unlink() {
    if (!pendingUnlink) return;
    try {
      await api.unlinkAccount(user.id, pendingUnlink);
    } finally {
      onChanged();
    }
  }

  function finishAdd() {
    setShowAdd(false);
    onChanged();
  }

  return (
    <>
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-center justify-between">
          <CardTitle>
            {t("users_linked_accounts")} ({accounts.length})
          </CardTitle>
          <Button variant="outline" size="sm" onClick={() => setShowAdd(!showAdd)}>
            <Link />
            {showAdd ? t("common:cancel") : t("users_link_add")}
          </Button>
        </CardHeader>
        <CardContent className="space-y-3">
          {showAdd && <AddLinkForm userId={user.id} onLinked={finishAdd} />}

          {accounts.length === 0 ? (
            <p className="text-sm text-muted-foreground">{t("users_no_linked")}</p>
          ) : (
            <div className="space-y-2">
              {accounts.map((acc) => (
                <div
                  key={acc.mc_uuid}
                  className="flex items-center justify-between gap-3 rounded-md border border-border/50 bg-muted/20 pl-3 pr-1 py-2 text-sm"
                >
                  <PlayerAvatar uuid={acc.mc_uuid} className="h-9 w-9" />
                  <div className="min-w-0 flex-1">
                    {acc.player_name && <span className="block truncate font-medium">{acc.player_name}</span>}
                    <span className="font-mono text-xs truncate block">{acc.mc_uuid}</span>
                    <div className="mt-0.5 text-xs text-muted-foreground">
                      {sourceLabel(acc.auth_source)} &middot; {formatAbsolute(acc.verified_at, i18n.language)}
                      {!acc.confirmed && (
                        <span
                          className="ml-2 rounded bg-amber-500/15 px-1.5 py-0.5 text-amber-800 dark:text-amber-200"
                          title={t("users_link_unconfirmed_hint")}
                        >
                          {t("users_link_unconfirmed")}
                        </span>
                      )}
                    </div>
                  </div>
                  <Button
                    variant="outline"
                    size="icon-sm"
                    className="mr-0.5 shrink-0 text-muted-foreground hover:text-destructive"
                    onClick={() => setPendingUnlink(acc.mc_uuid)}
                    aria-label={t("users_unlink_tooltip")}
                    title={t("users_unlink_tooltip")}
                  >
                    <Unlink />
                  </Button>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={pendingUnlink !== null}
        onOpenChange={() => setPendingUnlink(null)}
        title={t("users_unlink_dlg_title")}
        description={t("users_unlink_dlg_desc")}
        confirmLabel={t("users_unlink_btn")}
        onConfirm={unlink}
      />
    </>
  );
}
