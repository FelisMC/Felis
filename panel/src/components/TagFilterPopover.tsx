import { useEffect, useMemo, useRef, useState } from "react";
import { Check, ChevronDown, Search, Tag } from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";

export interface TagOption {
  key: string;
  label: string;
  count: number;
}

const SEARCH_THRESHOLD = 6;

function visibleTagOptions(
  tags: readonly TagOption[],
  selectedSet: ReadonlySet<string>,
  search: string,
): TagOption[] {
  const q = search.trim().toLowerCase();
  const picked: TagOption[] = [];
  const rest: TagOption[] = [];
  for (const tag of tags) {
    if (q && !tag.label.toLowerCase().includes(q)) continue;
    (selectedSet.has(tag.key) ? picked : rest).push(tag);
  }
  return [...picked, ...rest];
}

export function TagFilterPopover({
  tags,
  selected,
  onToggle,
  onClear,
  className,
}: {
  tags: readonly TagOption[];
  selected: readonly string[];
  onToggle: (key: string) => void;
  onClear: () => void;
  className?: string;
}) {
  const { t } = useTranslation("servers");
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: PointerEvent) => {
      if (rootRef.current?.contains(e.target as Node)) return;
      setOpen(false);
      setSearch("");
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.stopPropagation();
      setOpen(false);
      setSearch("");
      triggerRef.current?.focus();
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const selectedSet = useMemo(() => new Set(selected), [selected]);
  const options = useMemo(() => visibleTagOptions(tags, selectedSet, search), [tags, selectedSet, search]);

  return (
    <div ref={rootRef} className={cn("relative", className)}>
      <button
        ref={triggerRef}
        type="button"
        aria-label={t("tags_filter_label")}
        aria-expanded={open}
        aria-haspopup="true"
        onClick={() => {
          setOpen((prev) => {
            if (prev) setSearch("");
            return !prev;
          });
        }}
        className={cn(
          "flex h-8 w-full items-center justify-between gap-2 rounded-md border border-input bg-card px-2.5 py-1 text-[12.5px] text-foreground",
          "transition-[color,background-color,border-color,box-shadow] duration-150 hover:border-muted-foreground/35",
          "focus:outline-hidden focus:ring-2 focus:ring-ring/20 dark:bg-background",
          selected.length > 0 && "border-primary/45",
          open && "border-primary/70 ring-2 ring-ring/20",
        )}
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <Tag className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="truncate">{t("tags_label")}</span>
          {selected.length > 0 && (
            <span className="rounded bg-primary/15 px-1.5 text-[11px] font-medium leading-4 text-primary tabular-nums">
              {selected.length}
            </span>
          )}
        </span>
        <ChevronDown
          className={cn(
            "h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150 ease-out",
            open && "rotate-180",
          )}
          aria-hidden="true"
        />
      </button>

      {open && (
        <div
          className={cn(
            "absolute right-0 top-full z-50 mt-1 w-60 max-w-[calc(100vw-2rem)] rounded-lg border border-border",
            "bg-popover p-1.5 text-popover-foreground shadow-lg sm:left-0 sm:right-auto",
          )}
        >
          {tags.length > SEARCH_THRESHOLD && (
            <div className="relative mb-1 border-b border-border/60 pb-1.5">
              <Search
                className="pointer-events-none absolute left-2 top-2 h-3.5 w-3.5 text-muted-foreground"
                aria-hidden="true"
              />
              <input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={t("tags_search_placeholder")}
                aria-label={t("tags_search_placeholder")}
                className={cn(
                  "flex h-7 w-full rounded-md border border-input bg-background pl-7 pr-2 text-xs text-foreground placeholder:text-muted-foreground/70",
                  "focus-visible:border-primary/70 focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/20",
                )}
              />
            </div>
          )}

          <div role="group" aria-label={t("tags_label")} className="max-h-56 space-y-0.5 overflow-y-auto">
            {options.length === 0 ? (
              <p className="px-2 py-2 text-center text-xs text-muted-foreground">{t("tags_no_match")}</p>
            ) : (
              options.map((tag) => {
                const on = selectedSet.has(tag.key);
                return (
                  <button
                    key={tag.key}
                    type="button"
                    aria-pressed={on}
                    onClick={() => onToggle(tag.key)}
                    className={cn(
                      "flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12.5px] transition-colors duration-100",
                      "hover:bg-accent hover:text-accent-foreground focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40",
                      on && "bg-primary/8 font-medium text-foreground",
                    )}
                  >
                    <span className="flex h-3.5 w-3.5 shrink-0 items-center justify-center">
                      {on && <Check className="h-3.5 w-3.5 text-primary" aria-hidden="true" />}
                    </span>
                    <span className="min-w-0 flex-1 truncate">{tag.label}</span>
                    <span aria-hidden="true" className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                      {tag.count}
                    </span>
                  </button>
                );
              })
            )}
          </div>

          {selected.length > 0 && (
            <div className="mt-1 border-t border-border/60 pt-1">
              <button
                type="button"
                onClick={onClear}
                className={cn(
                  "w-full rounded-md px-2 py-1 text-center text-xs text-muted-foreground transition-colors",
                  "hover:bg-accent hover:text-foreground focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40",
                )}
              >
                {t("tags_clear")}
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
