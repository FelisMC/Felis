import { memoryLimit } from "@/lib/resourceUsage";

const SIZE_WITH_UNIT_RE = /^(\d+(?:\.\d+)?)\s*(gib|gi|gb|g|mib|mi|mb|m)?$/i;
const MIB_UNITS = new Set(["mib", "mi", "mb", "m"]);

export function hasExplicitUnit(s: string): boolean {
  const m = SIZE_WITH_UNIT_RE.exec(s.trim());
  return Boolean(m?.[2]);
}

// Bare numbers default to GiB; GiB/GB/G map to GiB and MiB/MB/M map to MiB.
export function parseGiB(s: string): number | null {
  const m = SIZE_WITH_UNIT_RE.exec(s.trim());
  if (!m) return null;
  const n = Number(m[1]);
  if (!Number.isFinite(n)) return null;
  const unit = m[2]?.toLowerCase();
  if (unit && MIB_UNITS.has(unit)) return n / 1024;
  return n;
}

export function isWholeGiB(n: number): boolean {
  return Math.abs(n - Math.round(n)) < 1e-9;
}

export function gibQuantity(n: number): string {
  return isWholeGiB(n) ? `${Math.round(n)}Gi` : `${Math.round(n * 1024)}Mi`;
}

/** quantityGiB writes a Kubernetes quantity for a form field: in GiB, or in MiB when two decimals would change it. */
export function quantityGiB(q: string | undefined): string {
  const bytes = memoryLimit(q);
  if (!bytes) return "";
  const mib = bytes / 2 ** 20;
  const gib = Math.round((mib / 1024) * 100) / 100;
  return Number.isInteger(mib) && gib * 1024 !== mib ? `${mib} MiB` : String(gib);
}
