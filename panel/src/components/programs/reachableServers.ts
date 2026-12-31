import { api } from "@/lib/api";
import { isSystemServer } from "@/lib/capabilities";
import { canManageRole } from "@/lib/ownership";
import type { ServerExtraPortRequest } from "@/lib/types";

/** ReachableServer is a server the caller may open to a program, with its extra ports. */
export interface ReachableServer {
  name: string;
  displayName?: string;
  extraPorts?: ServerExtraPortRequest[];
}

/** reachableServers lists the servers the caller manages; the API refuses every other one. */
export async function reachableServers(staff: boolean): Promise<ReachableServer[]> {
  if (staff) return (await api.fleet()).filter((s) => !isSystemServer(s.name));
  return (await api.myServers()).filter((s) => s.owned || canManageRole(s.accessRole ?? "none"));
}
