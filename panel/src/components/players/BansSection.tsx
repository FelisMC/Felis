import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { Ban, RotateCw, Undo2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { InlineConfirm } from "@/components/InlineConfirm";
import { api, humanizeError } from "@/lib/api";
import type { ListedPlayer } from "@/lib/types";
import { AccessListBody, LIST_ROW, ListedName, PlayerEntryRow, useOpenedList, usePlayerEntry } from "./AccessListParts";
import { changeFeedback, listedName } from "./accessLists.utils";
import { CollapsibleSection, FeedbackLine, type Feedback } from "./shared";

const BANNED = { changed: "servers:access_banned", unchanged: "servers:access_ban_already" };
const PARDONED = { changed: "servers:access_pardoned", unchanged: "servers:access_ban_absent" };

// A typed ban arms a full-sentence confirmation first; a row pardon uses the lighter inline confirmation.
export function BansSection({ name, defaultOpen = false }: { name: string; defaultOpen?: boolean }) {
  const { t } = useTranslation("servers");
  const list = useOpenedList(() => api.accessBanList(name), name, defaultOpen);
  const entry = usePlayerEntry(name, list.opened);
  const [armed, setArmed] = useState(false);
  const [banning, setBanning] = useState(false);
  const [pardoning, setPardoning] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<string | null>(null);
  const [fb, setFb] = useState<Feedback>(null);
  const { reload } = list;

  const arm = useCallback(() => {
    if (!entry.valid) {
      entry.setTouched(true);
      return;
    }
    setFb(null);
    setArmed(true);
  }, [entry]);

  const ban = useCallback(async () => {
    if (!entry.valid || banning) return;
    setFb(null);
    setBanning(true);
    try {
      setFb(changeFeedback(await api.accessBan(name, entry.player, entry.origin), BANNED, t));
      entry.reset();
      setArmed(false);
      reload();
    } catch (e) {
      setFb({ kind: "err", msg: humanizeError(e) });
    } finally {
      setBanning(false);
    }
  }, [name, entry, banning, reload, t]);

  const pardon = useCallback(
    async (p: ListedPlayer) => {
      setFb(null);
      setPardoning(p.uuid);
      try {
        setFb(changeFeedback(await api.accessPardon(name, p.uuid), PARDONED, t));
        reload();
      } catch (e) {
        setFb({ kind: "err", msg: humanizeError(e) });
      } finally {
        setPardoning(null);
        setConfirming(null);
      }
    },
    [name, reload, t],
  );

  const renderRow = (p: ListedPlayer, repeated: boolean) => (
    <div key={p.uuid} className={LIST_ROW} title={p.reason}>
      <span className="flex min-w-0 items-center gap-2">
        <Ban className="h-3.5 w-3.5 shrink-0 text-destructive/70" />
        <ListedName player={p} repeated={repeated} className="text-muted-foreground line-through decoration-destructive/30" />
      </span>
      {confirming === p.uuid ? (
        <InlineConfirm
          open={true}
          confirming={pardoning !== null}
          onConfirm={() => pardon(p)}
          onCancel={() => setConfirming(null)}
          confirmLabel={t("access_pardon_btn")}
          cancelLabel={t("access_cancel")}
          size="sm"
          className="flex shrink-0 items-center gap-1"
        />
      ) : (
        <Button
          variant="outline"
          size="sm"
          className="h-7 shrink-0 gap-1 px-2 text-xs"
          onClick={() => setConfirming(p.uuid)}
          disabled={pardoning !== null}
          aria-label={t("access_pardon_player", { player: listedName(p) })}
        >
          <Undo2 className="h-3.5 w-3.5" />
          <span>{t("access_pardon_btn")}</span>
        </Button>
      )}
    </div>
  );

  return (
    <CollapsibleSection
      icon={<Ban className="h-4 w-4" />}
      title={t("access_ban_title")}
      count={list.data && !list.loading && !list.error ? list.data.players.length : undefined}
      defaultOpen={defaultOpen}
      onOpenChange={list.onOpenChange}
      actions={
        list.opened && (
          <Button
            variant="outline"
            size="icon"
            className="h-7 w-7 shrink-0 text-muted-foreground"
            onClick={reload}
            disabled={list.loading}
            title={t("access_refresh")}
            aria-label={t("access_refresh")}
          >
            <RotateCw className={list.loading ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
          </Button>
        )
      }
    >
      <div className="space-y-3">
        <p className="text-xs text-muted-foreground">{t("access_ban_desc")}</p>
        <PlayerEntryRow entry={entry} disabled={banning} onEnter={arm} onEdit={() => setArmed(false)}>
          <Button size="default" variant="destructive" onClick={arm} disabled={!entry.valid || armed || banning}>
            <Ban className="h-3.5 w-3.5" />
            {t("access_ban_btn")}
          </Button>
        </PlayerEntryRow>
        {armed && entry.valid && (
          <div className="flex flex-wrap items-center gap-2 rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2">
            <p className="min-w-0 flex-1 text-xs text-foreground">{t("access_ban_confirm", { player: entry.player })}</p>
            <InlineConfirm
              open={true}
              confirming={banning}
              onConfirm={ban}
              onCancel={() => setArmed(false)}
              confirmLabel={t("access_ban_confirm_yes")}
              cancelLabel={t("access_cancel")}
              size="sm"
            />
          </div>
        )}
        <AccessListBody
          data={list.data}
          error={list.error}
          loading={list.loading}
          loadError={t("access_ban_load_error")}
          empty={t("access_ban_empty")}
          emptyHint={t("access_ban_empty_hint")}
          renderRow={renderRow}
        />
        <FeedbackLine fb={fb} />
      </div>
    </CollapsibleSection>
  );
}
