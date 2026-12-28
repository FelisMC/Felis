import type { TFunction } from "i18next";
import { useId } from "react";
import { useTranslation } from "react-i18next";
import { serverNow } from "@/lib/clock";
import type { UsageTone } from "@/lib/resourceUsage";
import { cn } from "@/lib/utils";

const HOUR_MS = 3600_000;
// Samples further apart than this belong to separate runs and are not joined.
const GAP_MS = 45_000;

const TONE_CLASS: Record<UsageTone, string> = {
  default: "text-primary",
  warn: "text-amber-500",
  danger: "text-destructive",
};

function formatAxisStart(
  count: number,
  minutes: number,
  t: TFunction,
): string {
  if (count < 2) return "";
  if (minutes >= 59) return t("chart_since_hour");
  return t("chart_since_minutes", { count: Math.max(minutes, 1) });
}

function formatAxisTime(at: number, locale: string): string {
  return new Date(at).toLocaleString(locale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

/** AreaChart starts its time axis at the oldest sample held, so a fresh start fills the width; without max the peak sets the scale. */
export function AreaChart({
  points,
  label,
  max,
  idle = false,
  tone = "default",
  until,
  format,
}: {
  points: { at: string; value: number }[];
  label: string;
  max?: number;
  idle?: boolean;
  tone?: UsageTone;
  /** The end of the time axis, instead of the current time. */
  until?: number;
  /** Prints the highest value under the curve. */
  format?: (value: number) => string;
}) {
  const { t, i18n } = useTranslation("common");
  const gradient = useId();
  const end = until ?? serverNow();
  const shown = points
    .map((p) => ({ at: Date.parse(p.at), value: p.value }))
    .filter((p) => p.at >= end - HOUR_MS);
  const drawn = shown.length >= 2;
  const start = shown[0]?.at ?? end;
  const span = Math.max(end - start, 1);
  const peak = Math.max(...shown.map((p) => p.value), 0);
  const top = Math.max(max ?? 0, peak * 1.15, 1);
  const x = (at: number) => ((at - start) / span) * 300;
  const y = (value: number) => 58 - (Math.min(value, top) / top) * 52;

  const runs: { at: number; value: number }[][] = [];
  for (const p of shown) {
    const run = runs[runs.length - 1];
    if (!run || p.at - run[run.length - 1].at > GAP_MS) runs.push([p]);
    else run.push(p);
  }
  const minutes = Math.round(span / 60_000);
  const past = until !== undefined && drawn;

  return (
    <div>
      <div className="relative">
        <svg
          role="img"
          aria-label={label}
          viewBox="0 0 300 60"
          preserveAspectRatio="none"
          className={cn("h-16 w-full animate-chart-draw", TONE_CLASS[tone])}
        >
          <defs>
            <linearGradient id={gradient} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="currentColor" stopOpacity="0.28" />
              <stop offset="100%" stopColor="currentColor" stopOpacity="0" />
            </linearGradient>
          </defs>
          <path
            d="M0 59.5H300"
            className="stroke-border"
            fill="none"
            vectorEffect="non-scaling-stroke"
          />
          {drawn &&
            runs.map((run, i) => {
              const line = run
                .map((p, j) => `${j === 0 ? "M" : "L"}${x(p.at).toFixed(1)},${y(p.value).toFixed(1)}`)
                .join(" ");
              if (run.length < 2) {
                return <circle key={i} cx={x(run[0].at)} cy={y(run[0].value)} r="2" fill="currentColor" />;
              }
              return (
                <g key={i}>
                  <path
                    d={`${line} L${x(run[run.length - 1].at).toFixed(1)},60 L${x(run[0].at).toFixed(1)},60 Z`}
                    fill={`url(#${gradient})`}
                  />
                  <path
                    d={line}
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    strokeLinejoin="round"
                    vectorEffect="non-scaling-stroke"
                  />
                </g>
              );
            })}
        </svg>
        {!drawn && (
          <p className="absolute inset-0 flex items-center justify-center text-[11px] text-muted-foreground">
            {t(idle ? "chart_no_data" : "chart_collecting")}
          </p>
        )}
      </div>
      <div className="mt-1 flex justify-between gap-2 text-[10px] text-muted-foreground">
        <span>{past ? formatAxisTime(start, i18n.language) : formatAxisStart(shown.length, minutes, t)}</span>
        {format && drawn && <span>{t("chart_peak", { value: format(peak) })}</span>}
        <span>{past ? formatAxisTime(end, i18n.language) : t("chart_now")}</span>
      </div>
    </div>
  );
}
