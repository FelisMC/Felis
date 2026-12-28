import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { Ban, Undo2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { InlineConfirm } from "@/components/InlineConfirm";
import { api } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { formatAbsolute, isExpired } from "@/lib/format";
import { useRefreshSignal } from "@/lib/hooks";
import type { ListedPlayer } from "@/lib/types";
import { cn } from "@/lib/utils";
import { AccessListBody, LIST_ROW, ListedName, PlayerEntryRow, useOpenedList, usePlayerEntry } from "./AccessListParts";
import { addErrorText, banEnd, changeFeedback, listedName, lookupSource, pardonErrorText } from "./accessLists.utils";
import { CollapsibleSection, FeedbackLine, ListRefreshButton } from "./shared";
import type { ChangeKeys, Feedback } from "./accessLists.utils";

const BANNED: ChangeKeys = {
  changed: "servers:access_banned",
  changedFrom: "servers:access_banned_from",
  unchanged: "servers:access_ban_already",
};
const PARDONED: ChangeKeys = { changed: "servers:access_pardoned", unchanged: "servers:access_ban_absent" };

export function BansSection({
  name,
  showIdentity,
  onBansChanged,
  defaultOpen = false,
}: {
  name: string;
  showIdentity: boolean;
  /** Refreshes the page's lists, this one included. */
  onBansChanged: () => void;
  defaultOpen?: boolean;
}) {
  const { t, i18n } = useTranslation("servers");
  const list = useOpenedList(() => api.accessBanList(name), name, defaultOpen);
  const entry = usePlayerEntry(name, list.opened);
  const [armed, setArmed] = useState(false);
  const [banning, setBanning] = useState(false);
  const [pardoning, setPardoning] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<string | null>(null);
  const [banFb, setBanFb] = useState<Feedback>(null);
  const [pardonFb, setPardonFb] = useState<Feedback>(null);
  const { reload } = list;
  useRefreshSignal(reload);

  const arm = useCallback(() => {
    if (!entry.valid) {
      entry.setTouched(true);
      return;
    }
    setBanFb(null);
    setPardonFb(null);
    setArmed(true);
  }, [entry]);

  const ban = useCallback(async () => {
    if (!entry.valid || banning) return;
    setBanFb(null);
    setBanning(true);
    try {
      const res = await api.accessBan(name, entry.player, entry.origin);
      setBanFb(changeFeedback(res, BANNED, t, lookupSource(entry.choice, t)));
      entry.reset();
      setArmed(false);
      onBansChanged();
    } catch (e) {
      setBanFb({ kind: "err", msg: addErrorText(e, entry, t) });
    } finally {
      setBanning(false);
    }
  }, [name, entry, banning, onBansChanged, t]);

  const pardon = useCallback(
    async (p: ListedPlayer) => {
      setBanFb(null);
      setPardonFb(null);
      setPardoning(p.uuid);
      try {
        setPardonFb(changeFeedback(await api.accessPardon(name, p.uuid), PARDONED, t));
        onBansChanged();
      } catch (e) {
        setPardonFb({ kind: "err", msg: pardonErrorText(e, p, t) });
      } finally {
        setPardoning(null);
        setConfirming(null);
      }
    },
    [name, onBansChanged, t],
  );

  const renderRow = (p: ListedPlayer, repeated: boolean) => {
    const ends = banEnd(p);
    const ended = ends !== null && isExpired(ends, serverNow());
    return (
      <div key={p.uuid} className={LIST_ROW} title={p.reason}>
        <span className="flex min-w-0 items-center gap-2">
          <Ban className="h-3.5 w-3.5 shrink-0 text-destructive/70" />
          <span className="flex min-w-0 flex-col">
            <ListedName
              player={p}
              repeated={repeated}
              showIdentity={showIdentity}
              className={cn("text-muted-foreground", !ended && "line-through decoration-destructive/30")}
            />
            {ends && (
              <span className="text-[11px] text-muted-foreground">
                {t(ended ? "access_ban_ended" : "access_ban_until", { time: formatAbsolute(ends, i18n.language) })}
              </span>
            )}
          </span>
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
            className="shrink-0 gap-1 px-2"
            onClick={() => setConfirming(p.uuid)}
            disabled={pardoning !== null}
            aria-label={t("access_pardon_player", { player: listedName(p) })}
          >
            <Undo2 />
            <span>{t("access_pardon_btn")}</span>
          </Button>
        )}
      </div>
    );
  };

  return (
    <CollapsibleSection
      icon={<Ban className="h-4 w-4" />}
      title={t("access_ban_title")}
      count={list.count}
      defaultOpen={defaultOpen}
      onOpenChange={list.onOpenChange}
      actions={list.opened && <ListRefreshButton loading={list.loading} onClick={reload} />}
    >
      <div className="space-y-3">
        <p className="text-xs text-muted-foreground">{t("access_ban_desc")}</p>
        <PlayerEntryRow entry={entry} disabled={banning} onEnter={arm} onEdit={() => setArmed(false)}>
          <Button size="default" variant="destructive" onClick={arm} disabled={!entry.valid || armed || banning}>
            <Ban />
            {t("access_ban_btn")}
          </Button>
        </PlayerEntryRow>
        {armed && entry.valid && (
          <Callout tone="destructive" className="flex flex-wrap items-center px-3 py-2">
            <p className="min-w-0 flex-1 text-foreground">{t("access_ban_confirm", { player: entry.player })}</p>
            <InlineConfirm
              open={true}
              confirming={banning}
              onConfirm={ban}
              onCancel={() => setArmed(false)}
              confirmLabel={t("access_ban_confirm_yes")}
              cancelLabel={t("access_cancel")}
              size="sm"
            />
          </Callout>
        )}
        <FeedbackLine fb={banFb} />
        <AccessListBody
          data={list.data}
          error={list.error}
          loading={list.loading}
          loadError={t("access_ban_load_error")}
          empty={t("access_ban_empty")}
          emptyHint={t("access_ban_empty_hint")}
          renderRow={renderRow}
        />
        <FeedbackLine fb={pardonFb} />
      </div>
    </CollapsibleSection>
  );
}
