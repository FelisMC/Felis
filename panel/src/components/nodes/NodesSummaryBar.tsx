import { Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { formatBytes } from "@/lib/format";
import { NODE_SEARCH_THRESHOLD, type NodeHealthCategory } from "@/lib/nodes";
import { cn } from "@/lib/utils";
import type { NodeFilterValue } from "./distributedNodes.utils";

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

  const items = [
    { value: "online", label: t("nodes_status_online"), count: counts.online, dot: "bg-primary", always: true },
    { value: "attention", label: t("nodes_status_attention"), count: counts.attention, dot: "bg-amber-500", always: false },
    { value: "offline", label: t("nodes_status_offline"), count: counts.offline, dot: "bg-destructive", always: false },
    {
      value: "fenced",
      label: t("nodes_status_fenced"),
      count: counts.fenced,
      dot: "bg-muted-foreground/70",
      always: false,
    },
  ] as const;

  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/65 px-4 py-2 text-xs text-muted-foreground">
      <div className="flex flex-wrap items-center gap-1">
        <button
          type="button"
          aria-pressed={effectiveFilter === "all"}
          onClick={() => onFilterChange("all")}
          className={cn(
            "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 transition-colors",
            effectiveFilter === "all"
              ? "border-border bg-accent font-medium text-foreground"
              : "border-transparent hover:bg-accent hover:text-foreground",
          )}
        >
          <span className="tabular-nums">{t("nodes_count", { count: totalNodes })}</span>
        </button>
        <span className="px-0.5 opacity-40">·</span>
        {items
          .filter((item) => item.always || item.count > 0)
          .map((item) => (
            <button
              key={item.value}
              type="button"
              aria-pressed={effectiveFilter === item.value}
              onClick={() => onFilterChange(item.value)}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 transition-colors",
                effectiveFilter === item.value
                  ? "border-border bg-accent font-medium text-foreground"
                  : "border-transparent hover:bg-accent hover:text-foreground",
              )}
            >
              <span className={cn("h-1.5 w-1.5 rounded-full", item.dot)} />
              <span>{item.label}</span>
              <span className="font-mono tabular-nums text-foreground">{item.count}</span>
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
