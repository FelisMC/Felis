import { Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { formatBytes } from "@/lib/format";
import { NODE_SEARCH_THRESHOLD, type NodeHealthCategory } from "@/lib/nodes";
import { cn } from "@/lib/utils";
import { HEALTH_DOT_CLASS, type NodeFilterValue } from "./distributedNodes.utils";

const HEALTH_ORDER: readonly NodeHealthCategory[] = ["online", "attention", "offline", "fenced"];

interface NodesSummaryBarProps {
  totalNodes: number;
  effectiveFilter: NodeFilterValue;
  counts: Record<NodeHealthCategory, number>;
  clusterFreeBytes: number;
  clusterCapBytes: number;
  search: string;
  onFilterChange: (next: NodeFilterValue) => void;
  onSearchChange: (next: string) => void;
}

export function NodesSummaryBar({
  totalNodes,
  effectiveFilter,
  counts,
  clusterFreeBytes,
  clusterCapBytes,
  search,
  onFilterChange,
  onSearchChange,
}: NodesSummaryBarProps) {
  const { t } = useTranslation(["servers"]);

  const shown = HEALTH_ORDER.filter((value) => value === "online" || counts[value] > 0);
  const pill = (value: NodeFilterValue) => cn(
    "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 transition-colors",
    effectiveFilter === value
      ? "border-border bg-accent font-medium text-foreground"
      : "border-transparent hover:bg-accent hover:text-foreground",
  );

  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/65 px-4 py-2 text-xs text-muted-foreground">
      <div className="flex flex-wrap items-center gap-1">
        <button type="button" aria-pressed={effectiveFilter === "all"} onClick={() => onFilterChange("all")} className={pill("all")}>
          <span className="tabular-nums">{t("nodes_count", { count: totalNodes })}</span>
        </button>
        <span className="px-0.5 opacity-40">·</span>
        {shown.map((value) => (
          <button
            key={value}
            type="button"
            aria-pressed={effectiveFilter === value}
            onClick={() => onFilterChange(value)}
            className={pill(value)}
          >
            <span className={cn("h-1.5 w-1.5 rounded-full", HEALTH_DOT_CLASS[value])} />
            <span>{t(`nodes_status_${value}`)}</span>
            <span className="font-mono tabular-nums text-foreground">{counts[value]}</span>
          </button>
        ))}
        {clusterCapBytes > 0 && (
          <>
            <span className="px-0.5 opacity-40">·</span>
            <span>
              {t("nodes_free_memory")}{" "}
              <span className="font-mono tabular-nums text-foreground">{formatBytes(clusterFreeBytes)}</span>
              {" / "}
              <span className="font-mono tabular-nums">{formatBytes(clusterCapBytes)}</span>
            </span>
          </>
        )}
      </div>

      {totalNodes > NODE_SEARCH_THRESHOLD && (
        <div className="relative w-52">
          <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-muted-foreground" />
          <Input
            value={search}
            onChange={(e) => onSearchChange(e.target.value)}
            placeholder={t("nodes_search_placeholder")}
            aria-label={t("nodes_search_placeholder")}
            className="h-7 pl-7 text-xs"
          />
        </div>
      )}
    </div>
  );
}
