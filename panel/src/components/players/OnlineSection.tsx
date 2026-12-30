import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { Ban, Loader2, LogOut, Users } from "lucide-react";
import { Button } from "@/components/ui/button";
import { InlineConfirm } from "@/components/InlineConfirm";
import { api, humanizeError } from "@/lib/api";
import { useAsync, useRefreshSignal } from "@/lib/hooks";
import { LIST_ROW } from "./AccessListParts";
import { PlayerAvatar } from "./PlayerAvatar";
import { CollapsibleSection, FeedbackLine, ListRefreshButton, LoadError, PagerFooter, SearchBox, usePagedNames } from "./shared";
import { rconReply, type Feedback } from "./accessLists.utils";

type RowAction = "kick" | "ban";

const OUTCOME: Record<RowAction, { changed: string; unchanged: string }> = {
  kick: { changed: "access_kicked", unchanged: "access_kick_absent" },
  ban: { changed: "access_banned", unchanged: "access_ban_already" },
};

// Refresh rosters manually to avoid issuing repeated RCON commands per viewer.
export function OnlineSection({
  name,
  canManage,
  onBansChanged,
  defaultOpen = true,
}: {
  name: string;
  canManage: boolean;
  /** Refreshes the page's lists, this one included. */
  onBansChanged: () => void;
  defaultOpen?: boolean;
}) {
  const { t } = useTranslation("servers");
  const { data, error, loading, reload } = useAsync(() => api.accessPlayers(name), [name]);
  useRefreshSignal(reload);
  const [updatedAt, setUpdatedAt] = useState<Date | null>(null);
  const [confirming, setConfirming] = useState<{ player: string; action: RowAction } | null>(null);
  const [pending, setPending] = useState<{ player: string; action: RowAction } | null>(null);
  const [fb, setFb] = useState<Feedback>(null);

  // Stamps the last successful read, so the roster's freshness stays visible.
  useEffect(() => {
    if (data) setUpdatedAt(new Date());
  }, [data]);

  const online = data?.online ?? 0;
  const max = data?.max ?? 0;
  const players = useMemo(() => data?.players ?? [], [data]);
  const raw = data?.output?.trim() ?? "";
  // The tally says someone is on but no names parsed (a non-vanilla list format): report the count and point at the raw reply rather than show a false empty.
  const namesUnavailable = online > 0 && players.length === 0;

  const { query, onQuery, q, shown, showSearch, pageItems, pageCount, clampedPage, needFooter, setPage } =
    usePagedNames(players);

  const run = useCallback(
    async (playerName: string, action: RowAction) => {
      setFb(null);
      setPending({ player: playerName, action });
      try {
        const res =
          action === "kick"
            ? await api.accessKick(name, playerName)
            : await api.accessBan(name, playerName, { joined: true });
        const text = OUTCOME[action][res.changed ? "changed" : "unchanged"];
        setFb({ kind: "ok", ...rconReply(res.output, t(text, { player: playerName })) });
        if (action === "ban") onBansChanged();
        else reload();
      } catch (e) {
        setFb({ kind: "err", msg: humanizeError(e) });
      } finally {
        setPending(null);
        setConfirming(null);
      }
    },
    [name, reload, onBansChanged, t],
  );

  return (
    <CollapsibleSection
      icon={<Users className="h-4 w-4" />}
      title={t("access_online_title")}
      count={(() => {
        if (loading || error) return undefined;
        return max > 0 ? `${online} / ${max}` : online;
      })()}
      defaultOpen={defaultOpen}
      actions={<ListRefreshButton loading={loading} onClick={reload} />}
    >
      <div className="space-y-3">
        <div className="flex items-center justify-between gap-2">
          <p className="text-xs text-muted-foreground">{t("access_online_desc")}</p>
          {updatedAt && !loading && (
            <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
              {t("access_updated_at", { time: updatedAt.toLocaleTimeString() })}
            </span>
          )}
        </div>
        {canManage && (
          <p className="text-xs text-muted-foreground">
            {t("access_op_hint")}{" "}
            <Link className="font-medium text-primary hover:underline" to={`/servers/${name}`}>
              {t("access_open_console")}
            </Link>
          </p>
        )}

        {(() => {
          if (loading && !data) {
            return (
              <div className="flex items-center gap-2 py-2 text-xs text-muted-foreground">
                <Loader2 className="h-3.5 w-3.5 animate-spin" /> {t("log_connecting")}
              </div>
            );
          }
          if (error) {
            return <LoadError message={t("access_online_load_error")} error={error} />;
          }
          if (players.length === 0) {
            return (
              <div className="rounded-md border border-dashed border-border bg-muted/20 px-4 py-8 text-center">
                {namesUnavailable ? (
                  <>
                    <p className="text-sm text-muted-foreground">
                      {t("access_online_names_unavailable", { count: online })}
                    </p>
                    <p className="mt-1 text-xs text-muted-foreground/80">
                      {t("access_online_names_unavailable_hint")}
                    </p>
                  </>
                ) : (
                  <p className="text-sm text-muted-foreground">{t("access_online_empty")}</p>
                )}
              </div>
            );
          }
          return (
            <div className="space-y-2">
              {showSearch && <SearchBox value={query} onChange={onQuery} />}

              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                {shown.length === 0 ? (
                  <div className="col-span-full py-6 text-center text-xs text-muted-foreground">
                    {t("access_search_no_match", { query: query.trim() })}
                  </div>
                ) : (
                  pageItems.map((p) => {
                    const c = confirming && confirming.player === p ? confirming : null;
                    return (
                      <div key={p} className={LIST_ROW}>
                        <span className="flex min-w-0 items-center gap-2">
                          <PlayerAvatar uuid={data?.mc_uuids[p]} />
                          <span className="truncate font-mono text-[13px] font-medium text-foreground" title={p}>{p}</span>
                        </span>
                        {c ? (
                          <InlineConfirm
                            open={true}
                            confirming={pending !== null}
                            onConfirm={() => run(p, c.action)}
                            onCancel={() => setConfirming(null)}
                            confirmLabel={c.action === "kick" ? t("access_kick_btn") : t("access_ban_btn")}
                          cancelLabel={t("access_cancel")}
                          size="sm"
                          className="flex shrink-0 items-center gap-1"
                        />
                      ) : (
                        <div className="flex shrink-0 items-center gap-1.5">
                          <Button
                            variant="outline"
                            size="sm"
                            className="h-6 px-2 text-[11px] gap-1"
                            onClick={() => setConfirming({ player: p, action: "kick" })}
                            disabled={pending !== null}
                            title={t("access_kick_btn")}
                          >
                            <LogOut className="h-3 w-3 shrink-0" />
                            <span>{t("access_kick_btn")}</span>
                          </Button>
                          <Button
                            variant="outline"
                            size="sm"
                            className="h-6 px-2 text-[11px] gap-1 text-destructive hover:border-destructive/40 hover:bg-destructive/10 hover:text-destructive"
                            onClick={() => setConfirming({ player: p, action: "ban" })}
                            disabled={pending !== null}
                            title={t("access_ban_btn")}
                          >
                            <Ban className="h-3 w-3 shrink-0" />
                            <span>{t("access_ban_btn")}</span>
                          </Button>
                        </div>
                      )}
                    </div>
                  );
                })
              )}
            </div>

            {needFooter && (
              <PagerFooter
                q={q}
                shownCount={shown.length}
                total={players.length}
                pageCount={pageCount}
                clampedPage={clampedPage}
                onPage={setPage}
              />
            )}
          </div>
          );
        })()}

        {/* The raw RCON reply, for servers whose "list" format the parser cannot read. */}
        {!loading && !error && raw && (
          <details className="text-xs">
            <summary className="cursor-pointer select-none text-muted-foreground transition-colors hover:text-foreground">
              {t("access_online_raw")}
            </summary>
            <pre className="mt-1.5 whitespace-pre-wrap wrap-break-word rounded-md border border-border bg-muted/30 p-2.5 font-mono text-foreground">
              {raw}
            </pre>
          </details>
        )}

        <FeedbackLine fb={fb} />
      </div>
    </CollapsibleSection>
  );
}
