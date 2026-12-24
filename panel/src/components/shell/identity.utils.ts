import type { Identity } from "@/lib/types";

const UUID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

/** accountLabel names the account; an account created by an in-game code has only a UUID as its username and gets no label. */
export function accountLabel(identity: Identity | null): string | undefined {
  if (identity?.email) return identity.email;
  return UUID.test(identity?.username ?? "") ? undefined : identity?.username;
}
