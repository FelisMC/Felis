import type { Identity, LinkedAccount } from "@/lib/types";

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
