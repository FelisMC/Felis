import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

/** cn merges conditional class names and resolves Tailwind conflicts. */
export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}

export type RovingAxis = "horizontal" | "vertical" | "both";

/** nextRovingIndex returns where a roving-focus key moves among total items, or null for other keys. */
export function nextRovingIndex(key: string, current: number, total: number, axis: RovingAxis = "both"): number | null {
  if (key === "Home") return 0;
  if (key === "End") return total - 1;
  const across = axis !== "vertical";
  const down = axis !== "horizontal";
  if ((across && key === "ArrowLeft") || (down && key === "ArrowUp")) return (current - 1 + total) % total;
  if ((across && key === "ArrowRight") || (down && key === "ArrowDown")) return (current + 1) % total;
  return null;
}
