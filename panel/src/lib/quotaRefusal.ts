import type { TFunction } from "i18next";
import type { QuotaExcess } from "./types";

// The API counts CPU in millicores, and memory and storage in MB.
const UNIT: Readonly<Record<QuotaExcess["resource"], number>> = { servers: 1, cpu_milli: 1000, memory_mb: 1024, storage_mb: 1024 };

/** quotaRefusalText names each quota cap a change would pass, with the usage before and after it. */
export function quotaRefusalText(over: QuotaExcess[], t: TFunction): string {
  const items = over.map(({ resource, used, after, limit }) => {
    const amount = (n: number) => Number((n / UNIT[resource]).toFixed(2));
    return t(`servers:quota_over_${resource}`, { used: amount(used), after: amount(after), limit: amount(limit) });
  });
  return t("servers:quota_over", { items: items.join(" ") });
}
