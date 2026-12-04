import { useState } from "react";
import { Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { PHASE_KEY, shownPhase } from "@/components/PhaseBadge";
import { formatBytes } from "@/lib/format";
import { NODE_MANY_SERVERS_THRESHOLD, NODE_SERVERS_INITIAL_LIMIT, serverRowCategory, type NodeHealthCategory, type NodeServerCategory } from "@/lib/nodes";
import type { FleetServer, HostOverview, NodeFreeMemory, NodeUsage } from "@/lib/types";
import { cn } from "@/lib/utils";

type NodeServerFilterValue = "all" | NodeServerCategory;

function serverDotClass(server: FleetServer): string {
  const phase = shownPhase(server);
  if (phase === "Failed") return "bg-destructive";
  if (phase === "Starting") return "bg-amber-500";
  if (phase === "Running") return "bg-primary";
  return "bg-muted-foreground/60";
}

function serverCellMeta(server: FleetServer, t: (key: string) => string): { text: string; className: string } {
  const phase = shownPhase(server);
  if (phase === "Running") {
    return { text: `${server.playersOnline}/${server.playersMax}`, className: "tabular-nums text-muted-foreground" };
  }
  const label = t(PHASE_KEY[phase] ?? "servers:phase_stopped");
  if (phase === "Failed") return { text: label, className: "text-destructive" };
  if (phase === "Starting") return { text: label, className: "text-amber-600 dark:text-amber-400" };
  return { text: label, className: "text-muted-foreground" };
}

export function NodeServerPanel({
  felisVersion,
  servers,
}: {
  felisVersion?: string;
  servers: FleetServer[];
}) {
  const { t } = useTranslation("servers");
  const [filter, setFilter] = useState<NodeServerFilterValue>("all");
  const [query, setQuery] = useState("");
  const [showAll, setShowAll] = useState(false);

  if (servers.length === 0) {
    return (
      <p className="text-xs text-muted-foreground">
        {felisVersion ? t("nodes_node_empty_servers_version", { version: felisVersion }) : t("nodes_node_empty_servers")}
      </p>
    );
  }

  const isMany = servers.length > NODE_MANY_SERVERS_THRESHOLD;
  const runCount = servers.filter((s) => serverRowCategory(s) === "running").length;
  const errCount = servers.filter((s) => serverRowCategory(s) === "failed").length;
  const stopCount = servers.filter((s) => serverRowCategory(s) === "stopped").length;
  const effectiveFilter =
    !isMany ||
    filter === "all" ||
    (filter === "running" && runCount > 0) ||
    (filter === "failed" && errCount > 0) ||
    (filter === "stopped" && stopCount > 0)
      ? filter
      : "all";

  const q = query.trim().toLowerCase();
  const filtered = servers.filter((s) => {
    if (isMany && effectiveFilter !== "all" && serverRowCategory(s) !== effectiveFilter) return false;
    if (isMany && q) {
      return s.name.toLowerCase().includes(q) || (s.displayName?.toLowerCase().includes(q) ?? false);
    }
    return true;
  });

  const limit = isMany && !showAll ? NODE_SERVERS_INITIAL_LIMIT : filtered.length;
  const shown = filtered.slice(0, limit);
  const scrollable = isMany && showAll && filtered.length > NODE_SERVERS_INITIAL_LIMIT;

  return (
    <div className="space-y-2">
      {isMany && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1" role="group" aria-label={t("nodes_srv_filter_label")}>
            {(
              [
                { value: "all", label: t("nodes_srv_filter_all"), count: servers.length, dot: "" },
                { value: "running", label: t("nodes_srv_filter_running"), count: runCount, dot: "bg-primary" },
                { value: "failed", label: t("nodes_srv_filter_failed"), count: errCount, dot: "bg-destructive" },
                { value: "stopped", label: t("nodes_srv_filter_stopped"), count: stopCount, dot: "bg-muted-foreground/60" },
              ] as const
            )
              .filter((pill) => pill.value === "all" || pill.count > 0)
              .map((pill) => (
                <button
                  key={pill.value}
                  type="button"
                  aria-pressed={effectiveFilter === pill.value}
                  onClick={() => setFilter(pill.value)}
                  className={cn(
                    "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] transition-colors",
                    effectiveFilter === pill.value
                      ? "border-border bg-card font-medium text-foreground"
                      : "border-transparent text-muted-foreground hover:bg-accent hover:text-foreground",
                  )}
                >
                  {pill.dot && <span className={cn("h-1.5 w-1.5 rounded-full", pill.dot)} />}
                  <span>{pill.label}</span>
                  <span className="font-mono tabular-nums">{pill.count}</span>
                </button>
              ))}
          </div>
          <div className="relative w-44">
            <Search className="pointer-events-none absolute left-2 top-1.5 h-3.5 w-3.5 text-muted-foreground" />
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("nodes_srv_search_placeholder")}
              aria-label={t("nodes_srv_search_placeholder")}
              className="h-7 bg-card pl-7 text-xs"
            />
          </div>
        </div>
      )}

      {filtered.length === 0 ? (
        <p className="py-2 text-xs text-muted-foreground">{t("nodes_srv_empty_filtered")}</p>
      ) : (
        <div className={cn(scrollable && "max-h-56 overflow-y-auto pr-1")}>
          <div className="grid grid-cols-[repeat(auto-fill,minmax(176px,1fr))] gap-1.5">
            {shown.map((s) => {
              const meta = serverCellMeta(s, (k) => t(k));
              return (
                <div
                  key={s.name}
                  title={s.displayName ? `${s.displayName} (${s.name})` : s.name}
                  className="flex min-w-0 items-center justify-between gap-2 rounded-md border border-border/80 bg-card px-2.5 py-1.5 text-xs"
                >
                  <span className="flex min-w-0 items-center gap-1.5">
                    <span className={cn("h-1.5 w-1.5 shrink-0 rounded-full", serverDotClass(s))} />
                    <span className="truncate font-mono font-medium text-foreground">{s.name}</span>
                  </span>
                  <span className={cn("shrink-0 text-[11px]", meta.className)}>{meta.text}</span>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {isMany && filtered.length > NODE_SERVERS_INITIAL_LIMIT && (
        <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5 text-[11px] text-muted-foreground">
          <span>
            {showAll
              ? `${shown.length} / ${filtered.length}`
              : t("nodes_srv_showing_subset", { shown: shown.length, total: filtered.length })}
          </span>
          <button
            type="button"
            onClick={() => setShowAll((prev) => !prev)}
            className="font-medium text-primary hover:underline"
          >
            {showAll
              ? t("nodes_srv_collapse", { limit: NODE_SERVERS_INITIAL_LIMIT })
              : t("nodes_srv_show_all", { total: filtered.length })}
          </button>
        </div>
      )}
    </div>
  );
}

export function NodeLoadCell({
  ready,
  category,
  usage,
  freeMem,
  hostMemory,
}: {
  ready: boolean;
  category: NodeHealthCategory;
  usage?: NodeUsage;
  freeMem?: NodeFreeMemory;
  hostMemory?: HostOverview["memory"];
}) {
  if (!ready) return <span className="text-muted-foreground">—</span>;
  let capBytes: number | undefined;
  if (freeMem?.capacity && freeMem.capacity > 0) {
    capBytes = freeMem.capacity;
  } else if (hostMemory?.total && hostMemory.total > 0) {
    capBytes = hostMemory.total;
  }
  let inferredUsedBytes: number | undefined;
  if (capBytes !== undefined && freeMem) {
    inferredUsedBytes = Math.max(0, capBytes - freeMem.bytes);
  } else if (capBytes !== undefined && hostMemory) {
    inferredUsedBytes = Math.max(0, hostMemory.total - hostMemory.available);
  }
  const usedBytes = usage?.memoryBytes ?? inferredUsedBytes;

  if (usage?.cpuMilli == null && (usedBytes == null || capBytes == null)) {
    return <span className="text-muted-foreground">—</span>;
  }

  const pct =
    usedBytes != null && capBytes != null && capBytes > 0
      ? Math.min(100, Math.max(0, Math.round((usedBytes / capBytes) * 100)))
      : null;

  return (
    <div className="space-y-1">
      <div className="font-mono text-xs tabular-nums text-foreground">
        {usage?.cpuMilli != null && <span>CPU {usage.cpuMilli}m</span>}
        {usedBytes != null && capBytes != null && (
          <span className="text-muted-foreground">
            {usage?.cpuMilli != null ? " · " : ""}
            {formatBytes(usedBytes)} / {formatBytes(capBytes)}
          </span>
        )}
      </div>
      {pct !== null && (
        <div className="h-[3px] w-24 overflow-hidden rounded-full bg-border/80">
          <div
            className={cn("h-full rounded-full", category === "online" && pct < 85 ? "bg-primary" : "bg-amber-500")}
            style={{ width: `${pct}%` }}
          />
        </div>
      )}
    </div>
  );
}

