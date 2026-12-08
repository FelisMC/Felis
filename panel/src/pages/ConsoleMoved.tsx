import { useCallback, useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { ExternalLink, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AuthLayout } from "@/components/AuthLayout";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { api } from "@/lib/api";
import { isJobFailed } from "@/lib/domain";
import { usePolling } from "@/lib/hooks";
import { DNS_NAME_RE } from "@/pages/admin/platform/hostConfig.shared";

const POLL_MS = 2000;

async function servedAdminHost(): Promise<string> {
  const res = await fetch("/config.json", { cache: "no-store" });
  if (!res.ok) return "";
  const cfg = (await res.json()) as { adminHostname?: unknown } | null;
  return typeof cfg?.adminHostname === "string" ? cfg.adminHostname.toLowerCase() : "";
}

/** ConsoleMoved follows a task that moves the admin console: it links the new address only once the server serves it. */
export function ConsoleMoved() {
  const { t } = useTranslation("admin");
  const [params] = useSearchParams();
  const expected = (params.get("host") ?? "").toLowerCase();
  const taskId = params.get("task");
  const port = params.get("mode") === "local" && window.location.port ? `:${window.location.port}` : "";
  const back = params.get("from") === "setup" ? "/setup" : "/admin/platform?tab=access";
  const [target, setTarget] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);

  const check = useCallback(async () => {
    if (!DNS_NAME_RE.test(expected)) return;
    try {
      if ((await servedAdminHost()) === expected) {
        setTarget(`https://${expected}${port}/`);
        return;
      }
    } catch {
      // The control plane restarts while the change applies.
    }
    if (!taskId) return;
    try {
      const task = await api.nodeTask(taskId);
      if (isJobFailed(task.state)) setFailure(task.error || t("node_control_state_failed"));
    } catch {
      // This address stops answering admin requests once the change applies.
    }
  }, [expected, port, taskId, t]);

  useEffect(() => {
    void check();
  }, [check]);
  usePolling(check, target || failure ? null : POLL_MS);

  if (failure) {
    return (
      <AuthLayout title={t("console_moved_failed_title")}>
        <Card>
          <CardContent className="space-y-4 pt-6 text-sm">
            <p role="alert" className="text-muted-foreground">
              {failure}
            </p>
            <Button asChild variant="outline" className="w-full">
              <Link to={back}>{t("console_moved_back")}</Link>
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
