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

export interface RemovalActor {
  isOwner: boolean;
  isAdmin: boolean;
  accessRole: EffectiveAccessRole;
  isProtected?: boolean;
  isProgram?: boolean;
}

/** canDeleteServer includes the owner of a program, which is never given up to somebody else. */
export function canDeleteServer(who: RemovalActor): boolean {
  const ownProgram = !!who.isProgram && who.accessRole === AccessRoles.Owner;
  return who.isOwner || ((who.isAdmin || ownProgram) && !who.isProtected);
}

/** Reports whether the caller may give the server up: its owner and the platform's staff, unless it is protected. */
export function canReleaseServer(role: EffectiveAccessRole, isProtected?: boolean): boolean {
  return !isProtected && (role === AccessRoles.Owner || role === AccessRoles.Admin);
}

/** Reports whether the caller may withdraw a pending release or deletion. */
export function canCancelRetire(retiring: RetireState, who: RemovalActor): boolean {
  if (retiring.delete) return canDeleteServer(who);
  return who.isOwner || canReleaseServer(who.accessRole, who.isProtected);
}
