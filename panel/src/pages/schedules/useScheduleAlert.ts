import { useLocation } from "react-router";
import { api } from "@/lib/api";
import { useAsync } from "@/lib/hooks";
import type { Schedule } from "@/lib/types";

const needsAttention = (s: Schedule) => s.enabled && (s.last_result === "failed" || s.last_result === "missed");

/** useScheduleAlert reports an enabled task whose last run failed or was missed, read again on every tab of the server. */
export function useScheduleAlert(server: string, canManage: boolean): boolean {
  const { pathname } = useLocation();
  const { data } = useAsync(
    async () => ({ server, alert: canManage && (await api.listSchedules(server)).schedules.some(needsAttention) }),
    [server, canManage, pathname],
    { keepPrevious: true },
  );
  return data?.server === server && data.alert;
}
