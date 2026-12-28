import { useEffect, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { NavLink, useLocation } from "react-router";
import type { LucideIcon } from "lucide-react";
import { cn, nextRovingIndex } from "@/lib/utils";
import { useScrollToTop } from "@/components/MainScroll";
import { useSlidingIndicator, type IndicatorRect } from "@/lib/motion";

export interface PageTab<K extends string> {
  key: K;
  label: string;
  icon?: LucideIcon;
}

export function PageTabs<K extends string>({ tabs, value, onChange, label, idPrefix }: {
  tabs: readonly PageTab<K>[];
  value: K;
  onChange: (key: K) => void;
  label: string;
  idPrefix: string;
}) {
  const list = useRef<HTMLDivElement>(null);
  const toTop = useScrollToTop();
  const shown = useRef(value);
  const indicator = useSlidingIndicator(list, '[aria-selected="true"]', `${value}:${tabs.length}`, "x");
  const hasMore = useMoreTabs(list, tabs.length);
  useEffect(() => {
    list.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" });
    if (shown.current === value) return;
    shown.current = value;
    toTop();
  }, [value, toTop]);

  function move(event: KeyboardEvent<HTMLDivElement>) {
    const current = tabs.findIndex((tab) => tab.key === value);
    const next = nextRovingIndex(event.key, current, tabs.length, "horizontal");
    if (next === null) return;
    event.preventDefault();
    event.currentTarget.querySelectorAll<HTMLElement>('[role="tab"]')[next]?.focus();
    onChange(tabs[next].key);
  }

  return (
    <div ref={list} role="tablist" aria-label={label} onKeyDown={move} className={cn(ROW, hasMore && FADE_RIGHT)}>
      <TabUnderline indicator={indicator} />
      {tabs.map(({ key, label: text, icon }) => {
        const selected = key === value;
        return (
          <button
            key={key}
            type="button"
            role="tab"
            id={`${idPrefix}-tab-${key}`}
            aria-controls={selected ? `${idPrefix}-panel-${key}` : undefined}
            aria-selected={selected}
            tabIndex={selected ? 0 : -1}
            onClick={() => { if (!selected) onChange(key); }}
            className={tabClass(selected)}
          >
            <TabFace icon={icon} text={text} selected={selected} sliding={indicator.ready} />
          </button>
        );
      })}
    </div>
  );
}

export interface LinkTab {
  to: string;
  label: string;
  icon?: LucideIcon;
  end?: boolean;
  /** alert is the text of a warning dot behind the label. */
  alert?: string;
}

export function LinkTabs({ tabs, label }: { tabs: readonly LinkTab[]; label: string }) {
  const navRef = useRef<HTMLElement>(null);
  const { pathname } = useLocation();
  const indicator = useSlidingIndicator(navRef, '[aria-current="page"]', `${pathname}:${tabs.length}`, "x");
  const hasMore = useMoreTabs(navRef, tabs.length);
  useEffect(() => {
    navRef.current?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [pathname, tabs.length]);
  return (
    <nav ref={navRef} aria-label={label} className={cn(ROW, hasMore && FADE_RIGHT)}>
      <TabUnderline indicator={indicator} />
      {tabs.map(({ to, label: text, icon, end, alert }) => (
        <NavLink key={to} to={to} end={end} className={({ isActive }) => tabClass(isActive)}>
          {({ isActive }) => <TabFace icon={icon} text={text} selected={isActive} sliding={indicator.ready} alert={alert} />}
        </NavLink>
      ))}
    </nav>
  );
}

const ROW = cn(
  "relative flex min-w-0 max-w-full gap-1 overflow-x-auto scrollbar-none [&::-webkit-scrollbar]:hidden",
  "scroll-px-10 px-1 md:px-0",
);

const FADE_RIGHT = "[mask-image:linear-gradient(to_right,#000_calc(100%_-_2.5rem),transparent)]";

/** useMoreTabs reports whether tabs continue past the right edge of a scrollable row. */
function useMoreTabs(rowRef: RefObject<HTMLElement | null>, count: number): boolean {
  const [more, setMore] = useState(false);
  useEffect(() => {
    const row = rowRef.current;
    if (!row) return;
    const measure = () => setMore(row.scrollWidth - row.clientWidth - row.scrollLeft > 1);
    const observer = new ResizeObserver(measure);
    for (const element of [row, ...row.children]) observer.observe(element);
    row.addEventListener("scroll", measure, { passive: true });
    return () => {
      observer.disconnect();
      row.removeEventListener("scroll", measure);
    };
  }, [rowRef, count]);
  return more;
}

function tabClass(selected: boolean) {
  return cn(
    "group relative inline-flex shrink-0 whitespace-nowrap pb-2 pt-0.5 text-[13px] transition-colors duration-150 focus-visible:outline-hidden",
    selected ? "font-medium text-foreground" : "text-muted-foreground hover:text-foreground",
  );
}

function TabUnderline({ indicator }: { indicator: IndicatorRect }) {
  if (!indicator.ready) return null;
  return (
    <span
      aria-hidden="true"
      className={cn(
        "pointer-events-none absolute bottom-0 left-0 h-[1.5px] rounded-full bg-primary motion-reduce:transition-none",
        indicator.animate && "transition-glide-x",
      )}
      style={{
        transform: `translateX(${indicator.start + 6}px)`,
        width: `${Math.max(0, indicator.size - 12)}px`,
      }}
    />
  );
}

export function AlertDot({ text }: { text: string }) {
  return <span role="img" aria-label={text} title={text} className="h-1.5 w-1.5 shrink-0 rounded-full bg-destructive" />;
}

function TabFace({ icon: Icon, text, selected, sliding = false, alert }: {
  icon?: LucideIcon;
  text: string;
  selected: boolean;
  sliding?: boolean;
  alert?: string;
}) {
  return (
    <>
      <span
        className={cn(
          "inline-flex items-center gap-1.5 rounded-md px-2 py-1 transition-[background-color,scale] duration-150 ease-out",
          "group-hover:bg-accent/60 group-active:scale-[0.98] group-focus-visible:ring-2 group-focus-visible:ring-ring/40",
        )}
      >
        {Icon && (
          <Icon
            className={cn(
              "h-3.5 w-3.5 shrink-0 transition-colors duration-150",
              selected ? "text-foreground" : "text-muted-foreground group-hover:text-foreground",
            )}
            aria-hidden="true"
          />
        )}
        {text}
        {alert && <AlertDot text={alert} />}
      </span>
      {!sliding && (
        <span
          aria-hidden="true"
          className={cn(
            "absolute inset-x-1.5 -bottom-px h-[1.5px] rounded-full transition-colors duration-150",
            selected ? "bg-primary" : "bg-transparent",
          )}
        />
      )}
    </>
  );
}
