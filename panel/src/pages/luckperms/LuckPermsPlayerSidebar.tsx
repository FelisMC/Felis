import type { SubmitEvent } from "react";
import { Loader2, Users } from "lucide-react";
import { useTranslation } from "react-i18next";
import { PlayerAvatar } from "@/components/players/PlayerAvatar";
import { ListRefreshButton, LoadError } from "@/components/players/shared";
import { SearchInput } from "@/components/SearchInput";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import type { AsyncState } from "@/lib/hooks";
import type { PlayersResult } from "@/lib/types";
import { cn } from "@/lib/utils";

export function LuckPermsPlayerSidebar({
  searchQuery,
  onSearchQueryChange,
  onSearch,
  submitting,
  roster,
  selectedPlayer,
  onSelectPlayer,
}: {
  searchQuery: string;
  onSearchQueryChange: (value: string) => void;
  onSearch: (e: SubmitEvent) => void;
  submitting: boolean;
  roster: AsyncState<PlayersResult | null>;
  selectedPlayer: string;
  onSelectPlayer: (player: string) => void;
}) {
  const { t } = useTranslation("servers");
  const onlinePlayers = roster.data?.players ?? [];
  const online = roster.data?.online ?? 0;

  function renderOnlinePlayersList() {
    if (roster.loading && onlinePlayers.length === 0) {
      return (
        <div className="flex justify-center py-6">
          <Loader2 className="h-5 w-5 animate-spin text-primary" />
        </div>
      );
    }
    if (roster.error) {
      return (
        <div className="px-2 py-4">
          <LoadError message={t("access_online_load_error")} error={roster.error} />
        </div>
      );
    }
    if (onlinePlayers.length === 0) {
      return (
        <p className="text-xs text-muted-foreground/60 text-center py-8 italic select-none">
          {online > 0 ? t("access_online_names_unavailable", { count: online }) : t("access_online_empty")}
        </p>
      );
    }
    return onlinePlayers.map((player) => (
      <button
        key={player}
        type="button"
        disabled={submitting}
        onClick={() => onSelectPlayer(player)}
        className={cn(
          "flex w-full items-center justify-between rounded-md border px-3 py-2 text-left font-mono text-xs transition-colors",
          "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40",
          "disabled:pointer-events-none disabled:opacity-50",
          selectedPlayer === player
            ? "bg-primary/10 border-primary/20 text-primary font-semibold"
            : "hover:bg-muted/40 text-muted-foreground bg-transparent border-transparent",
        )}
      >
        <span className="flex min-w-0 items-center gap-2">
          <PlayerAvatar uuid={roster.data?.mc_uuids[player]} className="h-5 w-5" />
          <span className="truncate">{player}</span>
        </span>
        {selectedPlayer === player && <div className="h-1.5 w-1.5 rounded-full bg-primary" />}
      </button>
    ));
  }

  return (
    <Card className="lg:col-span-1 flex flex-col lg:h-[calc(100vh-14rem)] lg:min-h-[500px] lg:max-h-[700px] overflow-hidden">
      <CardHeader className="shrink-0">
        <CardTitle className="flex items-center gap-2">
          <Users className="h-4 w-4 text-primary" />
          {t("luckperms_batch_players")}
        </CardTitle>
      </CardHeader>
      <div className="p-3 shrink-0">
        <form onSubmit={onSearch} className="grid grid-cols-1 gap-2">
          <SearchInput
            value={searchQuery}
            onChange={onSearchQueryChange}
            placeholder={t("luckperms_player_placeholder")}
            aria-label={t("luckperms_player_lookup")}
            className="min-w-0 font-mono"
            autoComplete="off"
            disabled={submitting}
          />
          <Button type="submit" variant="outline" disabled={submitting || !searchQuery.trim()}>
            {t("luckperms_lookup_btn")}
          </Button>
        </form>
      </div>
      <div className="flex items-center justify-between px-4 py-1 shrink-0 bg-muted/40 border-y border-border/30">
        <span className="text-[10px] font-bold text-muted-foreground uppercase tracking-wider">
          {t("access_online_title")}
        </span>
        <ListRefreshButton loading={roster.loading} onClick={roster.reload} />
      </div>
      <CardContent className="p-2 overflow-y-auto max-h-48 lg:max-h-none flex-1 space-y-0.5 min-h-0">
        {renderOnlinePlayersList()}
      </CardContent>
    </Card>
  );
}
