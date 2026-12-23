import { useTranslation } from "react-i18next";
import { HostTaskStatus, type useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";

/** SetupTaskMessage reports how the host task started from this step ended; a check shows its whole log. */
export function SetupTaskMessage({ host }: { host: Pick<ReturnType<typeof useHostTask>, "error" | "started"> }) {
  const { t } = useTranslation("admin");
  const { error, started } = host;
  if (error) return <MessageLine kind="error" message={error} />;
  if (!started) return null;
  if (started.request.action === "domain-check") return <HostTaskStatus task={started} />;
  if (isJobSucceeded(started.state)) return <MessageLine kind="success" message={t("node_control_stage_complete")} />;
  if (isJobFailed(started.state)) return <MessageLine kind="error" message={started.error || t("node_control_state_failed")} />;
  return null;
}
