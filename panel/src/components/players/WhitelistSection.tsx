import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { ListChecks, Loader2, Plus, RotateCw, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { InlineConfirm } from "@/components/InlineConfirm";
import { api, humanizeError } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { ListedPlayer } from "@/lib/types";
import { AccessListBody, LIST_ROW, ListedName, PlayerEntryRow, useOpenedList, usePlayerEntry } from "./AccessListParts";
import { changeFeedback, listedName } from "./accessLists.utils";
import { CollapsibleSection, FeedbackLine, type Feedback } from "./shared";

const ADDED = { changed: "servers:access_whitelist_added", unchanged: "servers:access_whitelist_already" };
const REMOVED = { changed: "servers:access_whitelist_removed", unchanged: "servers:access_whitelist_absent" };

export function WhitelistSection({ name, defaultOpen = false }: { name: string; defaultOpen?: boolean }) {
  const { t } = useTranslation("servers");
  const list = useOpenedList(() => api.accessWhitelistList(name), name, defaultOpen);
  const entry = usePlayerEntry(name, list.opened);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<string | null>(null);
  const [fb, setFb] = useState<Feedback>(null);
  const { reload } = list;

  const add = useCallback(async () => {
    if (!entry.valid || adding) {
      entry.setTouched(true);
      return;
    }
    setFb(null);
    setAdding(true);
    try {
      setFb(changeFeedback(await api.accessWhitelistAdd(name, entry.player, entry.origin), ADDED, t));
      entry.reset();
      reload();
    } catch (e) {
      setFb({ kind: "err", msg: humanizeError(e) });
    } finally {
      setAdding(false);
    }
  }, [name, entry, adding, reload, t]);

  const remove = useCallback(
    async (p: ListedPlayer) => {
      setFb(null);
      setRemoving(p.uuid);
      try {
        setFb(changeFeedback(await api.accessWhitelistRemove(name, p.uuid), REMOVED, t));
        reload();
      } catch (e) {
        setFb({ kind: "err", msg: humanizeError(e) });
      } finally {
        setRemoving(null);
        setConfirming(null);
      }
    },
    [name, reload, t],
  );

  const renderRow = (p: ListedPlayer, repeated: boolean) => (
    <div key={p.uuid} className={LIST_ROW}>
      <ListedName player={p} repeated={repeated} />
      {/* One tap arms the row and a second removes it, so a stray tap never drops a player. */}
      {confirming === p.uuid ? (
        <InlineConfirm
          open={true}
          confirming={removing !== null}
          onConfirm={() => remove(p)}
          onCancel={() => setConfirming(null)}
          confirmLabel={t("access_remove")}
          cancelLabel={t("access_cancel")}
          size="sm"
          className="flex shrink-0 items-center gap-1"
        />
      ) : (
        <button
          type="button"
          onClick={() => setConfirming(p.uuid)}
          disabled={removing !== null}
          aria-label={t("access_whitelist_remove", { player: listedName(p) })}
          title={t("access_whitelist_remove", { player: listedName(p) })}
          className={cn(
            "inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted-foreground",
            "transition-colors hover:bg-destructive/10 hover:text-destructive disabled:opacity-40",
          )}
        >
          <X className="h-3.5 w-3.5" />
        </button>
      )}
    </div>
  );

  return (
    <CollapsibleSection
      icon={<ListChecks className="h-4 w-4" />}
      title={t("access_whitelist_title")}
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
        <p className="text-xs text-muted-foreground">{t("access_whitelist_desc")}</p>
        <PlayerEntryRow entry={entry} disabled={adding} onEnter={add}>
          <Button size="default" onClick={add} disabled={!entry.valid || adding}>
            {adding ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
            {t("access_whitelist_add")}
          </Button>
        </PlayerEntryRow>
        <AccessListBody
          data={list.data}
          error={list.error}
          loading={list.loading}
          loadError={t("access_whitelist_load_error")}
          empty={t("access_whitelist_empty")}
          emptyHint={t("access_whitelist_empty_hint")}
          renderRow={renderRow}
        />
        <FeedbackLine fb={fb} />
      </div>
    </CollapsibleSection>
  );
}
