import { useTranslation } from "react-i18next";
import { HostTaskStatus, type useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { humanizeError } from "@/lib/api";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";

/** SetupTaskMessage reports how the host task started from this step ended, or why none can be started; a check shows its whole log. */
export function SetupTaskMessage({ host }: { host: Pick<ReturnType<typeof useHostTask>, "available" | "error" | "listError" | "started"> }) {
  const { t } = useTranslation("admin");
  const { available, error, listError, started } = host;
  if (error) return <MessageLine kind="error" message={error} />;
  if (!started) return listError && !available ? <MessageLine kind="error" message={humanizeError(listError)} /> : null;
  if (started.request.action === "domain-check") return <HostTaskStatus task={started} />;
  if (isJobSucceeded(started.state)) return <MessageLine kind="success" message={t("node_control_stage_complete")} />;
  if (isJobFailed(started.state)) return <MessageLine kind="error" message={started.error || t("node_control_state_failed")} />;
  return null;
}
