import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useLocation, useSearchParams } from "react-router";
import { ExternalLink, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AuthLayout } from "@/components/AuthLayout";
import { taskErrorText } from "@/components/hostTask.utils";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { api, isNotFound } from "@/lib/api";
import { isJobFailed, isJobSucceeded } from "@/lib/domain";
import { usePolling } from "@/lib/hooks";
import type { NodeControlTask } from "@/lib/types";
import { DNS_NAME_RE } from "@/pages/admin/platform/hostConfig.utils";

const POLL_MS = 2000;
/** How many unanswered checks in a row mark an address that has closed. */
const CLOSED_AFTER = 8;
/** How many checks in a row may miss the task before its result counts as unknown. */
const LOST_AFTER = 3;
const ADDRESS_RE = /^([^:]+)(:\d+)?$/;

/** servedAdminHost is the admin hostname this address serves, empty while the control plane restarts or once the address is gone. */
async function servedAdminHost(): Promise<string> {
  try {
    const res = await fetch("/config.json", { cache: "no-store" });
    if (!res.ok) return "";
    const cfg = (await res.json()) as { adminHostname?: unknown } | null;
    return typeof cfg?.adminHostname === "string" ? cfg.adminHostname.toLowerCase() : "";
  } catch {
    return "";
  }
}

/** ConsoleMoved follows a task that moves the admin console: it links the new address only once the server serves it. */
export function ConsoleMoved() {
  const { t } = useTranslation("admin");
  const [params] = useSearchParams();
  // Navigation state cannot come from a link on another site, unlike the query.
  const { state } = useLocation() as { state: { closesAddress?: boolean } | null };
  const closesAddress = state?.closesAddress === true;
  const address = (params.get("host") ?? "").toLowerCase();
  const taskId = params.get("task");
  const back = params.get("from") === "setup" ? "/setup?step=access" : "/admin/platform?tab=access";
  const [target, setTarget] = useState<string | null>(null);
  const [failure, setFailure] = useState<{ title: string; text: string } | null>(null);
  const silent = useRef(0);
  const lost = useRef(0);

  const check = useCallback(async () => {
    const [, expected = "", port = ""] = ADDRESS_RE.exec(address) ?? [];
    if (!DNS_NAME_RE.test(expected)) return;
    const url = `https://${expected}${port}/`;
    const portOnly = expected === window.location.hostname.toLowerCase();
    // An address that closes with the change never serves the new hostname, so its lasting silence marks the move.
    const endsSilent = portOnly || closesAddress;
    const served = await servedAdminHost();
    silent.current = served === "" ? silent.current + 1 : 0;
    if (served !== "" && (served === expected) !== portOnly) {
      setTarget(url);
      return;
    }
    let task: NodeControlTask | null = null;
    try {
      task = taskId ? await api.nodeTask(taskId) : null;
      lost.current = 0;
    } catch (e) {
      // This address stops answering admin requests once the change applies.
      lost.current = isNotFound(e) ? lost.current + 1 : 0;
    }
    const saved = task?.outcome === "saved";
    if (task && isJobFailed(task.state) && !saved) {
      const title = task.outcome === "unknown" ? "console_moved_unknown_title" : "console_moved_failed_title";
      setFailure({ title: t(title), text: taskErrorText(t, task) || t("node_control_state_failed") });
      return;
    }
    if (lost.current >= LOST_AFTER) {
      setFailure({ title: t("console_moved_unknown_title"), text: t("console_moved_unknown") });
      return;
    }
    const applied = saved || (task !== null && isJobSucceeded(task.state));
    const closed = silent.current >= CLOSED_AFTER || applied;
    if (endsSilent && closed) setTarget(url);
    else if (task) setTarget(null);
  }, [address, closesAddress, taskId, t]);

  useEffect(() => {
    void check();
  }, [check]);
  usePolling(check, failure ? null : POLL_MS);

  if (failure) {
    return (
      <AuthLayout title={failure.title}>
        <Card>
          <CardContent className="space-y-4 pt-6 text-sm">
            <p role="alert" className="text-muted-foreground">
              {failure.text}
            </p>
            <Button asChild variant="outline" className="w-full">
              <Link to={back} state={{ failedTask: taskId }}>{t("console_moved_back")}</Link>
            </Button>
          </CardContent>
        </Card>
      </AuthLayout>
    );
  }

  if (target) {
    return (
      <AuthLayout title={t("console_moved_title")}>
        <Card>
          <CardContent className="space-y-4 pt-6 text-sm">
            <p className="text-foreground">{t("console_moved_body", { url: target })}</p>
            <Button asChild className="w-full">
              <a href={target}>
                <ExternalLink />
                {t("console_moved_open")}
              </a>
            </Button>
            <p className="text-xs leading-relaxed text-muted-foreground">{t("console_moved_hint")}</p>
          </CardContent>
        </Card>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout title={t("console_moved_waiting_title")}>
      <Card>
        <CardContent className="space-y-4 pt-6 text-sm">
          <p role="status" className="flex items-start gap-2 text-muted-foreground">
            <Loader2 className="mt-0.5 h-4 w-4 shrink-0 animate-spin" aria-hidden="true" />
            {t("console_moved_waiting")}
          </p>
          <Button asChild variant="outline" className="w-full">
            <Link to={back}>{t("console_moved_back")}</Link>
          </Button>
        </CardContent>
      </Card>
    </AuthLayout>
  );
}
