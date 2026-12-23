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

/** quantityGiB writes a Kubernetes quantity in GiB for a form field. */
export function quantityGiB(q: string | undefined): string {
  const bytes = memoryLimit(q);
  return bytes ? String(Math.round((bytes / 2 ** 30) * 100) / 100) : "";
}
