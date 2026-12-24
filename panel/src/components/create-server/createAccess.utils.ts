import type { ServerQuota } from "@/lib/types";

export type CreateBlock = NonNullable<ServerQuota["reason"]> | "team_mode";

export const CREATE_BLOCK_TEXT: Record<CreateBlock, string> = {
  team_mode: "self_create_blocked_team",
  not_linked: "self_create_blocked_not_linked",
  self_service_disabled: "self_create_blocked_no_quota",
  software_unavailable: "self_create_blocked_software",
  quota_full: "self_create_quota_full",
};

/** createBlock names what keeps a regular user from creating a server, or null while it is unknown or allowed. */
export function createBlock(featuresLoaded: boolean, teamMode: boolean, quota: ServerQuota | null): CreateBlock | null {
  if (!featuresLoaded) return null;
  if (teamMode) return "team_mode";
  if (!quota || quota.canCreate) return null;
  // The API names a missing link first, but linking alone does not help an account without a quota.
  if (quota.source === "" || quota.limits?.max_servers === 0) return "self_service_disabled";
  return quota.reason ?? null;
}
