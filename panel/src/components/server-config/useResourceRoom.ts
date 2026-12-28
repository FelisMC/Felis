import { api } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import type { ServerStatus } from "@/lib/types";
import { currentAmounts, heldMemory, hostRoom, quotaRoom, type ResourceRoom } from "./resourceRoom.utils";

/** useResourceRoom reads how far the server's resources can be raised; room is null while unknown. */
export function useResourceRoom(
  data: ServerStatus,
  by: ResourceRoom["by"] | null,
): { room: ResourceRoom | null; withoutQuota: boolean } {
  const held = heldMemory(data);
  const host = useAsync(
    () => (by === "host" ? api.fleetUsage({ freeMemory: true }) : Promise.resolve(null)),
    [by, data.name, data.phase, held],
  );
  const quota = useAsync(
    () => (by === "quota" ? api.myServerQuota() : Promise.resolve(null)),
    [by, data.name, data.memory, data.storageSize, data.cpu],
  );
  const current = currentAmounts(data);

  if (host.data?.freeMemory) {
    return { room: { by: "host", max: hostRoom(host.data.freeMemory, data.nodeName, held), current }, withoutQuota: false };
  }
  if (quota.data?.limits) {
    return { room: { by: "quota", max: quotaRoom(quota.data, current), current }, withoutQuota: false };
  }
  return { room: null, withoutQuota: quota.data?.source === "" };
}
