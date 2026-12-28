import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { ListChecks, Plus, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { InlineConfirm } from "@/components/InlineConfirm";
import { api, humanizeError } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { ListedPlayer } from "@/lib/types";
import { AccessListBody, LIST_ROW, ListedName, PlayerEntryRow, useOpenedList, usePlayerEntry } from "./AccessListParts";
import { addErrorText, changeFeedback, listedName, lookupSource } from "./accessLists.utils";
import { CollapsibleSection, FeedbackLine, ListRefreshButton } from "./shared";
import type { ChangeKeys, Feedback } from "./accessLists.utils";

const ADDED: ChangeKeys = {
  changed: "servers:access_whitelist_added",
  changedFrom: "servers:access_whitelist_added_from",
  unchanged: "servers:access_whitelist_already",
  applied: { live: "servers:access_whitelist_added_live" },
};
const REMOVED: ChangeKeys = {
  changed: "servers:access_whitelist_removed",
  unchanged: "servers:access_whitelist_absent",
  applied: { live: "servers:access_whitelist_removed_live" },
};
const APPLIED_WHILE_OFF = { live: "servers:access_whitelist_applied_off", next_start: "servers:access_whitelist_applied_off" };

export function WhitelistSection({
  name,
  canManage,
  showIdentity,
  defaultOpen = false,
}: {
  name: string;
  canManage: boolean;
  showIdentity: boolean;
  defaultOpen?: boolean;
}) {
  const { t } = useTranslation("servers");
  const list = useOpenedList(() => api.accessWhitelistList(name), name, defaultOpen);
  const entry = usePlayerEntry(name, list.opened);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<string | null>(null);
  const [addFb, setAddFb] = useState<Feedback>(null);
  const [removeFb, setRemoveFb] = useState<Feedback>(null);
  const { reload } = list;
  const off = list.data?.enabled === false;

  const add = useCallback(async () => {
    if (!entry.valid || adding) {
      entry.setTouched(true);
      return;
    }
    setAddFb(null);
    setRemoveFb(null);
    setAdding(true);
    try {
      const res = await api.accessWhitelistAdd(name, entry.player, entry.origin);
      setAddFb(changeFeedback(res, off ? { ...ADDED, applied: APPLIED_WHILE_OFF } : ADDED, t, lookupSource(entry.choice, t)));
      entry.reset();
      reload();
    } catch (e) {
      setAddFb({ kind: "err", msg: addErrorText(e, entry, t) });
    } finally {
      setAdding(false);
    }
  }, [name, entry, adding, off, reload, t]);

  const remove = useCallback(
    async (p: ListedPlayer) => {
      setAddFb(null);
      setRemoveFb(null);
      setRemoving(p.uuid);
      try {
        const res = await api.accessWhitelistRemove(name, p.uuid);
        setRemoveFb(changeFeedback(res, off ? { ...REMOVED, applied: APPLIED_WHILE_OFF } : REMOVED, t));
        reload();
      } catch (e) {
        setRemoveFb({ kind: "err", msg: humanizeError(e) });
      } finally {
        setRemoving(null);
        setConfirming(null);
      }
    },
    [name, off, reload, t],
  );

  const renderRow = (p: ListedPlayer, repeated: boolean) => (
    <div key={p.uuid} className={LIST_ROW}>
      <ListedName player={p} repeated={repeated} showIdentity={showIdentity} />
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
      count={list.count}
      defaultOpen={defaultOpen}
      onOpenChange={list.onOpenChange}
      actions={list.opened && <ListRefreshButton loading={list.loading} onClick={reload} />}
    >
      <div className="space-y-3">
        <p className="text-xs text-muted-foreground">{t("access_whitelist_desc")}</p>
        {list.data && list.data.enabled !== true && (
          <Callout tone={off ? "warning" : "neutral"} role="status">
            <p className="font-medium">{t(off ? "access_whitelist_off" : "access_whitelist_unknown")}</p>
            <p>
              {t("access_whitelist_turn_on")}{" "}
              <Link className="font-medium text-primary hover:underline" to={`/servers/${name}`}>
                {t("access_open_console")}
              </Link>
            </p>
            {canManage && <p>{t("access_whitelist_turn_on_file")}</p>}
          </Callout>
        )}
        <PlayerEntryRow entry={entry} disabled={adding} onEnter={add}>
          <Button size="default" onClick={add} loading={adding} disabled={!entry.valid}>
            {!adding && <Plus />}
            {t("access_whitelist_add")}
          </Button>
        </PlayerEntryRow>
        <FeedbackLine fb={addFb} />
        <AccessListBody
          data={list.data}
          error={list.error}
          loading={list.loading}
          loadError={t("access_whitelist_load_error")}
          empty={t("access_whitelist_empty")}
          emptyHint={t("access_whitelist_empty_hint")}
          renderRow={renderRow}
        />
        <FeedbackLine fb={removeFb} />
      </div>
    </CollapsibleSection>
  );
}
