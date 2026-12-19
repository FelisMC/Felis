import { SystemSpace } from "./capabilities";
import { AccessRoles } from "./domain";
import type { AccessRole, MyServerView, RetireState, ServerStatus } from "./types";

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

/** Resolves the caller's effective role on a server from status first, then /me/servers. */
export function resolveServerAccessRole(
  isAdmin: boolean,
  status: Pick<ServerStatus, "accessRole"> | null | undefined,
  mine: readonly MyServerView[] | null | undefined,
  name: string,
): EffectiveAccessRole {
  if (status?.accessRole) return status.accessRole;
  const entry = (mine ?? []).find((s) => s.name === name);
  if (entry?.accessRole) return entry.accessRole;
  if (entry?.owned) return AccessRoles.Owner;
  return isAdmin ? AccessRoles.Admin : AccessRoles.None;
}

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

/** Reports whether the caller may withdraw a pending release or deletion. */
export function canCancelRetire(
  retiring: RetireState,
  who: { isOwner: boolean; isAdmin: boolean; actualOwned: boolean; isProtected?: boolean },
): boolean {
  if (retiring.delete) return canDeleteServer(who.isOwner, who.isAdmin, who.isProtected);
  return !who.isProtected && (who.isOwner || who.isAdmin || who.actualOwned);
}

export function canManage(
  isAdmin: boolean,
  mine: readonly MyServerView[] | null | undefined,
  name: string,
): boolean {
  if (isAdmin) return true;
  return (mine ?? []).some(
    (s) => s.name === name && (s.owned === true || s.accessRole === AccessRoles.Owner || s.accessRole === AccessRoles.Manager),
  );
}

/** Reports true while tier or non-admin server ownership has not yet resolved. */
export function ownershipPending(
  tierLoading: boolean,
  isAdmin: boolean,
  mine: readonly MyServerView[] | null | undefined,
  mineError: unknown,
): boolean {
  return tierLoading || (!isAdmin && mine == null && !mineError);
}
