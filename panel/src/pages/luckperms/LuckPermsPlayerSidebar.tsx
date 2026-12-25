import type { SubmitEvent } from "react";
import { Loader2, Users } from "lucide-react";
import { useTranslation } from "react-i18next";
import { SearchInput } from "@/components/SearchInput";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { cn } from "@/lib/utils";

export function LuckPermsPlayerSidebar({
  searchQuery,
  onSearchQueryChange,
  onSearch,
  submitting,
  playersLoading,
  onlinePlayers,
  selectedPlayer,
  onSelectPlayer,
}: {
  searchQuery: string;
  onSearchQueryChange: (value: string) => void;
  onSearch: (e: SubmitEvent) => void;
  submitting: boolean;
  playersLoading: boolean;
  onlinePlayers: string[];
  selectedPlayer: string;
  onSelectPlayer: (player: string) => void;
}) {
  const { t } = useTranslation("servers");

  function renderOnlinePlayersList() {
    if (playersLoading && onlinePlayers.length === 0) {
      return (
        <div className="flex justify-center py-6">
          <Loader2 className="h-5 w-5 animate-spin text-primary" />
        </div>
      );
    }
    if (onlinePlayers.length === 0) {
      return (
        <p className="text-xs text-muted-foreground/60 text-center py-8 italic select-none">
          {t("access_online_empty")}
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
        <span>{player}</span>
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
        <form onSubmit={onSearch}>
          <SearchInput
            value={searchQuery}
            onChange={onSearchQueryChange}
            placeholder="Steve"
            aria-label={t("luckperms_player_lookup")}
            className="font-mono"
            autoComplete="off"
            disabled={submitting}
          />
        </form>
      </div>
      <div className="px-4 py-1 shrink-0 bg-muted/40 border-y border-border/30">
        <span className="text-[10px] font-bold text-muted-foreground uppercase tracking-wider">
          {t("access_online_title")}
        </span>
      </div>
      <CardContent className="p-2 overflow-y-auto max-h-48 lg:max-h-none flex-1 space-y-0.5 min-h-0">
        {renderOnlinePlayersList()}
      </CardContent>
    </Card>
  );
}
