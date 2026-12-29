import type { ArchivePolicy } from "@/lib/types";

export type RetentionKey = keyof ArchivePolicy;
export type RetentionDraft = Record<RetentionKey, string>;

// Bounds the server enforces; allowZero admits 0 below min (off, none or forever).
export const RETENTION_BOUNDS: Record<RetentionKey, { min: number; max: number; allowZero?: boolean }> = {
  manualKeep: { min: 1, max: 100 },
  manualRetentionDays: { min: 1, max: 3650 },
  manualCooldownMinutes: { min: 0, max: 1440 },
  scheduledEveryHours: { min: 0, max: 720 },
  scheduledKeep: { min: 1, max: 100 },
  taskKeep: { min: 1, max: 100 },
  scheduledRetentionDays: { min: 1, max: 3650 },
  releasedRetentionDays: { min: 1, max: 3650 },
  maxStoreGiB: { min: 0, max: 2 ** 20 },
  auditRetentionDays: { min: 30, max: 3650, allowZero: true },
};

const RETENTION_KEYS = Object.keys(RETENTION_BOUNDS) as RetentionKey[];

export function retentionDraft(policy: ArchivePolicy): RetentionDraft {
  return Object.fromEntries(RETENTION_KEYS.map((key) => [key, String(policy[key])])) as RetentionDraft;
}

export function retentionPolicy(draft: RetentionDraft): ArchivePolicy {
  return Object.fromEntries(RETENTION_KEYS.map((key) => [key, Number(draft[key])])) as Record<RetentionKey, number>;
}

function retentionFieldValid(key: RetentionKey, value: string): boolean {
  const { min, max, allowZero } = RETENTION_BOUNDS[key];
  if (!/^\d+$/.test(value)) return false;
  const n = Number(value);
  return (n >= min && n <= max) || (!!allowZero && n === 0);
}

export function invalidRetentionKeys(draft: RetentionDraft): RetentionKey[] {
  return RETENTION_KEYS.filter((key) => !retentionFieldValid(key, draft[key]));
}
