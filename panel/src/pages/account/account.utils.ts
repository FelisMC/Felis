import type { Identity, LinkedAccount } from "@/lib/types";

/** An address the server has just verified, and the identity known before that. */
export interface ConfirmedEmail {
  email: string;
  before: Identity | null;
}

/** withConfirmedEmail shows a just verified address until a read of the identity brings anything new. */
export function withConfirmedEmail(identity: Identity | null, confirmed: ConfirmedEmail | null): Identity | null {
  if (!identity || !confirmed || confirmed.before !== identity) return identity;
  return { ...identity, email: confirmed.email, email_verified: true };
}

/** The sign-in methods of an account besides its linked Minecraft accounts. */
export interface SignInMethods {
  email: boolean;
  usablePasskeys: number;
  totp: boolean;
  password: boolean;
}

/** lacksSignInMethod reports whether none of the methods can sign the account in. */
export function lacksSignInMethod({ email, usablePasskeys, totp, password }: SignInMethods): boolean {
  return usablePasskeys === 0 && !email && !totp && !password;
}

/** mustKeepLastPasskey reports whether the server refuses to remove the only usable passkey. */
export function mustKeepLastPasskey({ email, usablePasskeys, totp, password }: SignInMethods): boolean {
  return usablePasskeys === 1 && !email && !totp && !password;
}

/** mustKeepLastLink reports whether the server refuses to unlink the only Minecraft account. */
export function mustKeepLastLink(identity: Identity | null, links: LinkedAccount[], methods: SignInMethods): boolean {
  if (identity?.is_admin || links.length > 1) return false;
  if (methods.email || methods.usablePasskeys > 0) return false;
  // An authenticator signs in by username, which the unlink replaces when it is the Minecraft UUID.
  return !methods.totp || identity?.username === links[0]?.mc_uuid;
}
