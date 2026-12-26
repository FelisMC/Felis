import type { HostOverview, OffsiteStatus } from "@/lib/types";

/** offsiteBadge names the state of the off-site copy; key is an admin text key. */
export function offsiteBadge(offsite: HostOverview["offsite"]) {
  const status = offsite.status as OffsiteStatus | undefined;
  if (!offsite.configured) return { variant: "muted", key: "offsite_state_off" } as const;
  if (offsite.syncing) return { variant: "default", key: "offsite_state_syncing" } as const;
  if (!status && !offsite.error) return { variant: "muted", key: "offsite_state_first" } as const;
  const stopped = status?.key_mismatch || status?.standby || status?.displaced;
  if (status?.last_success && !stopped && (!status.last_attempt || status.last_attempt <= status.last_success)) {
    return { variant: "default", key: "offsite_state_ok" } as const;
  }
  return { variant: "destructive", key: "offsite_state_attention" } as const;
}
