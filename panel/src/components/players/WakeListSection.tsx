import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { AlarmClock, Loader2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { api, humanizeError } from "@/lib/api";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { useAsync } from "@/lib/hooks";
import type { AllowlistEntry, AutostartPolicy } from "@/lib/types";
import { cn } from "@/lib/utils";
import { PlayerAvatar } from "./PlayerAvatar";
import { CollapsibleSection, FeedbackLine, ListRefreshButton, LoadError, PagerFooter, SearchBox, usePagedNames } from "./shared";
import type { Feedback } from "./accessLists.utils";

/** An account created from the game is named after its UUID, which says nothing more than the UUID. */
function accountName(e: AllowlistEntry): string | undefined {
  return e.username === e.mc_uuid ? undefined : e.username;
}

function knownName(e: AllowlistEntry): string | undefined {
  return e.player_name || accountName(e);
}

// Retain revoked wake rows so joining again cannot restore permission; edits work while stopped.
export function WakeListSection({
  name,
  policy,
  defaultOpen = false,
}: {
  name: string;
  policy?: AutostartPolicy;
  defaultOpen?: boolean;
}) {
  const { t, i18n } = useTranslation("servers");
  const { data, error, loading, reload } = useAsync(() => api.serverAllowlist(name), [name]);
  const [busy, setBusy] = useState<string | null>(null);
  const [fb, setFb] = useState<Feedback>(null);

  const entries = useMemo(() => data ?? [], [data]);
  const label = useCallback((e: AllowlistEntry) => knownName(e) ?? t("wake_list_unlinked"), [t]);
  // The shared list engine filters strings, so each entry is keyed by its names and UUID.
  const byKey = useMemo(
    () => new Map(entries.map((e) => [[e.player_name, e.username, e.mc_uuid].join("\u0000"), e])),
    [entries],
  );
  const keys = useMemo(() => [...byKey.keys()], [byKey]);
  const { query, onQuery, q, shown, showSearch, pageItems, pageCount, clampedPage, needFooter, setPage } =
    usePagedNames(keys);

  const toggle = useCallback(
    async (e: AllowlistEntry) => {
      const player = label(e);
      setFb(null);
      setBusy(e.mc_uuid);
      try {
        await api.setAllowlistWake(name, e.mc_uuid, !e.can_wake);
        setFb({
          kind: "ok",
          msg: t(e.can_wake ? "wake_list_revoked" : "wake_list_restored", { player }),
        });
        reload();
      } catch (err) {
        setFb({ kind: "err", msg: humanizeError(err) });
      } finally {
        setBusy(null);
      }
    },
    [name, label, reload, t],
  );

  const now = Date.now();
  const inactive = policy === "ownerOnly" || policy === "public";

  return (
    <CollapsibleSection
      icon={<AlarmClock className="h-4 w-4" />}
      title={t("wake_list_title")}
      count={!loading && !error ? entries.length : undefined}
      defaultOpen={defaultOpen}
      actions={<ListRefreshButton loading={loading} onClick={reload} />}
    >
      <div className="space-y-3">
        <p className="text-xs text-muted-foreground">{t("wake_list_desc")}</p>
        {inactive && (
          <p className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300">
            {t(policy === "public" ? "wake_list_inactive_public" : "wake_list_inactive_owner")}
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
            return <LoadError message={t("wake_list_load_error")} error={error} />;
          }
          if (entries.length === 0) {
            return (
              <div className="rounded-md border border-dashed border-border bg-muted/20 px-4 py-8 text-center">
                <p className="text-sm text-muted-foreground">{t("wake_list_empty")}</p>
                <p className="mt-1 text-xs text-muted-foreground/80">{t("wake_list_empty_hint")}</p>
              </div>
            );
          }
          return (
            <div className={cn("space-y-2 transition-opacity", loading && "pointer-events-none opacity-60")}>
              {showSearch && <SearchBox value={query} onChange={onQuery} />}

              <ul className="grid grid-cols-1 gap-2.5 md:grid-cols-2">
                {shown.length === 0 ? (
                  <li className="col-span-full py-6 text-center text-xs text-muted-foreground">
                    {t("access_search_no_match", { query: query.trim() })}
                  </li>
                ) : (
                  pageItems.map((key) => {
                    const e = byKey.get(key)!;
                    const player = label(e);
                    const account = accountName(e);
                    return (
                      <li
                        key={e.mc_uuid}
                        className={cn(
                          "flex items-center justify-between gap-3 rounded-lg border border-border p-2.5 transition-colors",
                          e.can_wake ? "bg-card/25 hover:bg-accent/40" : "bg-muted/30",
                        )}
                      >
                        <PlayerAvatar uuid={e.mc_uuid} className="h-8 w-8" />
                        <div className="min-w-0 flex-1">
                          <div className="flex min-w-0 items-center gap-2">
                          <span
                            className={cn(
                              "truncate text-sm font-medium",
                              (!knownName(e) || !e.can_wake) && "text-muted-foreground",
                            )}
                          >
                            {player}
                          </span>
                          {!e.can_wake && (
                            <Badge variant="muted" className="shrink-0 font-normal">
                              {t("wake_list_revoked_badge")}
                            </Badge>
                          )}
                        </div>
                        <p className="truncate text-[11px] text-muted-foreground">
                          <span className="font-mono" title={e.mc_uuid}>
                            {e.mc_uuid.slice(0, 8)}
                          </span>
                          {account && account !== player && ` · ${t("wake_list_account", { account })}`}
                          {" · "}
                          <span title={formatAbsolute(e.added_at, i18n.language)}>
                            {t("wake_list_joined", { when: formatRelative(e.added_at, now, i18n.language) })}
                          </span>
                        </p>
                      </div>
                      <Button
                        variant="outline"
                        size="sm"
                        className={cn("h-7 shrink-0", e.can_wake && "text-muted-foreground hover:border-destructive/40 hover:bg-destructive/10 hover:text-destructive")}
                        onClick={() => toggle(e)}
                        disabled={busy !== null}
                        aria-label={t(e.can_wake ? "wake_list_revoke_aria" : "wake_list_restore_aria", { player })}
                      >
                        {busy === e.mc_uuid && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                        {t(e.can_wake ? "wake_list_revoke" : "wake_list_restore")}
                      </Button>
                    </li>
                  );
                })
              )}
            </ul>

            {needFooter && (
              <PagerFooter
                q={q}
                shownCount={shown.length}
                total={entries.length}
                pageCount={pageCount}
                clampedPage={clampedPage}
                onPage={setPage}
              />
            )}
          </div>
          );
        })()}

        <FeedbackLine fb={fb} />
      </div>
    </CollapsibleSection>
  );
}
