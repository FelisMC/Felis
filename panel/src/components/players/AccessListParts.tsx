import { useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Loader2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import { MC_NAME } from "@/lib/naming";
import { cn } from "@/lib/utils";
import type { AccessListResult, ListedPlayer, PlayerIdentity } from "@/lib/types";
import {
  defaultSourceChoice,
  JOINED_SOURCE,
  listedName,
  originOf,
  repeatedNames,
  shortUUID,
  sourceLabel,
} from "./accessLists.utils";
import { PlayerAvatar } from "./PlayerAvatar";
import { LoadError, PagerFooter, PlayerField, SearchBox, usePagedNames } from "./shared";

/** Every list read starts a job on the world volume, so a list loads only once its section is first opened. */
export function useOpenedList(load: () => Promise<AccessListResult>, server: string, defaultOpen: boolean) {
  const [opened, setOpened] = useState(defaultOpen);
  const state = useAsync(() => (opened ? load() : Promise.resolve(null)), [server, opened]);
  const onOpenChange = (open: boolean) => {
    if (open) setOpened(true);
  };
  const count = state.data && !state.loading && !state.error ? state.data.players.length : undefined;
  return { ...state, opened, onOpenChange, count };
}

export function usePlayerEntry(server: string, enabled: boolean) {
  const sources = useAsync(
    () => (enabled ? api.accessSources(server).then((r) => r.sources) : Promise.resolve(null)),
    [server, enabled],
  );
  const [value, setValue] = useState("");
  const [touched, setTouched] = useState(false);
  const [picked, setPicked] = useState<string | null>(null);
  const list = useMemo(() => sources.data ?? [], [sources.data]);
  const choice = picked ?? defaultSourceChoice(list);
  const player = value.trim();
  const valid = MC_NAME.test(player);
  return {
    value,
    setValue,
    setTouched,
    choice,
    setChoice: setPicked,
    sources: list,
    sourcesError: sources.error,
    player,
    valid,
    invalid: touched && player.length > 0 && !valid,
    origin: originOf(choice),
    reset: () => {
      setValue("");
      setTouched(false);
    },
  };
}

export type PlayerEntry = ReturnType<typeof usePlayerEntry>;

/** The source comes first because the same name in two sources is two different players. */
export function PlayerEntryRow({
  entry,
  disabled,
  onEnter,
  onEdit,
  children,
}: {
  entry: PlayerEntry;
  disabled: boolean;
  onEnter: () => void;
  onEdit?: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation("servers");
  return (
    <div className="space-y-2">
      <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
        <Select
          value={entry.choice}
          disabled={disabled}
          onValueChange={(v) => {
            entry.setChoice(v);
            onEdit?.();
          }}
        >
          <SelectTrigger className="sm:w-52 sm:shrink-0" aria-label={t("access_source_label")}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {entry.sources.map((s) => (
              <SelectItem key={s.tag} value={s.tag} disabled={!s.lookup_available}>
                {s.lookup_available ? sourceLabel(s.tag, t) : t("access_source_no_lookup", { source: sourceLabel(s.tag, t) })}
              </SelectItem>
            ))}
            <SelectItem value={JOINED_SOURCE}>{t("access_source_joined")}</SelectItem>
          </SelectContent>
        </Select>
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <div className="min-w-0 flex-1">
            <PlayerField
              value={entry.value}
              onChange={(v) => {
                entry.setValue(v);
                onEdit?.();
              }}
              onEnter={onEnter}
              invalid={entry.invalid}
              disabled={disabled}
            />
          </div>
          {children}
        </div>
      </div>
      {entry.invalid && <p className="text-xs text-destructive">{t("access_player_invalid")}</p>}
      {entry.sourcesError != null && <LoadError message={t("access_sources_load_error")} error={entry.sourcesError} />}
      <p className="text-xs text-muted-foreground">
        {entry.choice === JOINED_SOURCE ? t("access_source_joined_hint") : t("access_source_hint")}
      </p>
    </div>
  );
}

const IDENTITY_KEY: Record<PlayerIdentity, string> = {
  premium: "access_identity_premium",
  third_party: "access_identity_third_party",
  offline: "access_identity_offline",
};

export function ListedName({
  player,
  repeated,
  showIdentity,
  className,
}: {
  player: ListedPlayer;
  repeated: boolean;
  /** Only where the proxy forwards identities; elsewhere every player has an offline UUID. */
  showIdentity: boolean;
  className?: string;
}) {
  const { t } = useTranslation("servers");
  const offline = player.identity === "offline";
  return (
    <span className="flex min-w-0 items-center gap-2">
      <PlayerAvatar uuid={player.mc_uuid ?? player.uuid} />
      <span className={cn("truncate font-mono text-[13px] font-medium", className)} title={`${listedName(player)}\n${player.uuid}`}>
        {listedName(player)}
        {repeated && <span className="ml-1.5 text-[11px] font-normal text-muted-foreground">{shortUUID(player.uuid)}</span>}
      </span>
      {showIdentity && (
        <Badge
          variant={offline ? "warning" : "muted"}
          className="shrink-0 font-normal"
          title={offline ? t("access_identity_offline_hint") : undefined}
        >
          {t(IDENTITY_KEY[player.identity])}
        </Badge>
      )}
    </span>
  );
}

/** Loading, empty, search, grid and paging shared by the whitelist and ban list. */
export function AccessListBody({
  data,
  error,
  loading,
  loadError,
  empty,
  emptyHint,
  renderRow,
}: {
  data: AccessListResult | null;
  error: unknown;
  loading: boolean;
  loadError: string;
  empty: string;
  emptyHint: string;
  renderRow: (player: ListedPlayer, repeated: boolean) => ReactNode;
}) {
  const { t } = useTranslation("servers");
  const players = useMemo(() => data?.players ?? [], [data]);
  const repeated = useMemo(() => repeatedNames(players), [players]);
  const { query, onQuery, q, shown, showSearch, pageItems, pageCount, clampedPage, needFooter, setPage } =
    usePagedNames(players, listedName);

  if (loading && !data) {
    return (
      <div className="flex items-center gap-2 py-2 text-xs text-muted-foreground">
        <Loader2 className="h-3.5 w-3.5 animate-spin" /> {t("access_list_loading")}
      </div>
    );
  }
  if (error) return <LoadError message={loadError} error={error} />;
  if (players.length === 0) {
    return (
      <div className="rounded-md border border-dashed border-border bg-muted/20 px-4 py-8 text-center">
        <p className="text-sm text-muted-foreground">{empty}</p>
        <p className="mt-1 text-xs text-muted-foreground/80">{emptyHint}</p>
      </div>
    );
  }
  return (
    <div className={cn("space-y-2 transition-opacity", loading && "pointer-events-none opacity-60")}>
      {showSearch && <SearchBox value={query} onChange={onQuery} />}
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
        {shown.length === 0 ? (
          <div className="col-span-full py-6 text-center text-xs text-muted-foreground">
            {t("access_search_no_match", { query: query.trim() })}
          </div>
        ) : (
          pageItems.map((p) => renderRow(p, repeated.has(listedName(p).toLowerCase())))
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
}

export const LIST_ROW = cn(
  "flex items-center justify-between gap-3 rounded-md border border-border/80 bg-card px-3 py-2 transition-colors",
  "hover:border-muted-foreground/30 hover:bg-accent/40",
);
