import { SystemSpace } from "./capabilities";
import { AccessRoles } from "./domain";
import type { AccessRole, RetireState } from "./types";

export type EffectiveAccessRole = AccessRole | "none";

const OPERABLE_ROLES: ReadonlySet<EffectiveAccessRole> = new Set([
  AccessRoles.Owner,
  AccessRoles.Admin,
  AccessRoles.Manager,
  AccessRoles.Operator,
]);

const MANAGEABLE_ROLES: ReadonlySet<EffectiveAccessRole> = new Set([
  AccessRoles.Owner,
  AccessRoles.Admin,
  AccessRoles.Manager,
]);

export function canOperateRole(role: EffectiveAccessRole): boolean {
  return OPERABLE_ROLES.has(role);
}

export function canManageRole(role: EffectiveAccessRole): boolean {
  return MANAGEABLE_ROLES.has(role);
}

export function isReadonlyRole(role: EffectiveAccessRole): boolean {
  return role === AccessRoles.Readonly;
}

/** Only the Owner may change the login space's files, restore its backups or edit its startup settings. */
export function loginOwnerOnly(name: string, isOwner: boolean): boolean {
  return name === SystemSpace.Login && !isOwner;
}

export function canDeleteServer(isOwner: boolean, isAdmin: boolean, isProtected?: boolean): boolean {
  return isOwner || (isAdmin && !isProtected);
}

/** Reports whether the caller may give the server up: its owner and the platform's staff, unless it is protected. */
export function canReleaseServer(role: EffectiveAccessRole, isProtected?: boolean): boolean {
  return !isProtected && (role === AccessRoles.Owner || role === AccessRoles.Admin);
}

/** Reports whether the caller may withdraw a pending release or deletion. */
export function canCancelRetire(
  retiring: RetireState,
  who: { isOwner: boolean; isAdmin: boolean; accessRole: EffectiveAccessRole; isProtected?: boolean },
): boolean {
  if (retiring.delete) return canDeleteServer(who.isOwner, who.isAdmin, who.isProtected);
  return who.isOwner || canReleaseServer(who.accessRole, who.isProtected);
}
