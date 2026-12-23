import type { UpdateWindow } from "@/lib/types";

export type WindowStatus = "unset" | "pending" | "active" | "expired";

export function windowStatus(window: UpdateWindow | null, now: number): WindowStatus {
  if (!window?.start || !window.end) return "unset";
  if (now < Date.parse(window.start)) return "pending";
  return now < Date.parse(window.end) ? "active" : "expired";
}
