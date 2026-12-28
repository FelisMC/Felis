import type { TFunction } from "i18next";
import { auditActionCodes } from "@/lib/auditLabels";
import type { AuditListParams } from "@/lib/types";

const PAGE_SIZE = 50;

export interface Filters {
  actor: string;
  action: string;
  server: string;
  since: string;
  until: string;
  q: string;
}

export const NO_FILTERS: Filters = { actor: "", action: "", server: "", since: "", until: "", q: "" };

// A datetime-local value is a wall-clock time in the browser's zone.
function toInstant(value: string): string | undefined {
  const date = new Date(value);
  return value && !Number.isNaN(date.getTime()) ? date.toISOString() : undefined;
}

export function listParams(t: TFunction, f: Filters): AuditListParams {
  const action = f.action.trim();
  return {
    actor: f.actor.trim() || undefined,
    action: action ? auditActionCodes(t, action) : undefined,
    server: f.server.trim() || undefined,
    since: toInstant(f.since),
    until: toInstant(f.until),
    q: f.q.trim() || undefined,
    limit: PAGE_SIZE,
  };
}

// Show a value that is not text the way JSON writes it.
function shown(value: unknown): string {
  return typeof value === "string" ? value : JSON.stringify(value);
}

// Pairs of `name_from` and `name_to` keys describe one change.
export function payloadChanges(payload: Record<string, unknown> | null): { name: string; from: string; to: string }[] {
  if (!payload) return [];
  return Object.keys(payload)
    .filter((key) => key.length > "_from".length && key.endsWith("_from") && `${key.slice(0, -5)}_to` in payload)
    .map((key) => {
      const name = key.slice(0, -5);
      return { name, from: shown(payload[key]), to: shown(payload[`${name}_to`]) };
    });
}

export function payloadFields(payload: Record<string, unknown> | null): string[] {
  const fields = payload?.fields;
  return Array.isArray(fields) ? fields.map(shown) : [];
}
