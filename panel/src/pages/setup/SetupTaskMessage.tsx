import { useTranslation } from "react-i18next";
import { HostTaskStatus, type useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { humanizeError } from "@/lib/api";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";

/** SetupTaskMessage reports how the host task started from this step ended, or why none can be started; a check and a failure show their log. */
export function SetupTaskMessage({ host }: { host: Pick<ReturnType<typeof useHostTask>, "available" | "error" | "listError" | "started"> }) {
  const { t } = useTranslation("admin");
  const { available, error, listError, started } = host;
  if (error) return <MessageLine kind="error" message={error} />;
  if (!started) return listError && !available ? <MessageLine kind="error" message={humanizeError(listError)} /> : null;
  if (started.request.action === "domain-check" || isJobFailed(started.state)) return <HostTaskStatus task={started} />;
  return isJobSucceeded(started.state) ? <MessageLine kind="success" message={t("node_control_stage_complete")} /> : null;
}
