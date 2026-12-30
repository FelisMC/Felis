import { serverNow } from "@/lib/clock";
import type { KeyGrant, KeyScope } from "@/lib/types";

export type KeyExpiry = "7" | "30" | "90" | "365";

/** What the form for a new key or application holds; scope is null until the person chooses one. */
export interface KeyAccess {
  scope: KeyScope | null;
  admin: boolean;
  expiry: KeyExpiry;
}

export const NEW_KEY_ACCESS: KeyAccess = { scope: null, admin: false, expiry: "90" };

const NORMAL_EXPIRIES: readonly KeyExpiry[] = ["30", "90", "365"];
const ADMIN_EXPIRIES: readonly KeyExpiry[] = ["7", "30", "90"];
const DAY_MS = 86_400_000;
// A minute short of the day count keeps the longest choices inside the server's limit.
const EXPIRY_MARGIN_MS = 60_000;

export function expiryOptions(admin: boolean): readonly KeyExpiry[] {
  return admin ? ADMIN_EXPIRIES : NORMAL_EXPIRIES;
}

/** keyGrant is the request form of the choices, or null while the scope is not chosen. */
export function keyGrant({ scope, admin, expiry }: KeyAccess): KeyGrant | null {
  if (!scope) return null;
  const expires = serverNow() + Number(expiry) * DAY_MS - EXPIRY_MARGIN_MS;
  return { scope, admin: admin || undefined, expires_at: new Date(expires).toISOString() };
}
