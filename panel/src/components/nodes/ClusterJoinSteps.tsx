import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import type { BuildInfo } from "@/lib/config";
import { useConfig } from "@/lib/hooks";

export const CLUSTER_UPGRADE_ID = "cluster-worker-upgrade";

const WORKER_INSTALL =
  "curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --worker";

interface JoinStep {
  key: string;
  noteKey?: string;
  commands: string[];
}

/** rerunStep repeats the controller's own install; a release stays at its version, a snapshot cannot be pinned. */
function rerunStep(build?: BuildInfo): JoinStep {
  const key = "node_control_cluster_step_rerun";
  if (!build) return { key, commands: [] };
  const ref = build.dev ? "main" : build.release;
  const args = build.dev ? "--dev" : `--version ${build.release}`;
  return {
    key,
    noteKey: build.dev ? "node_control_cluster_step_rerun_dev" : "node_control_cluster_step_rerun_release",
    commands: [`curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/${ref}/deploy/install.sh | sudo bash -s -- ${args}`],
  };
}

function joinSteps(workerInstall: string, build?: BuildInfo): JoinStep[] {
  return [
    { key: "node_control_cluster_step_allow", commands: ["sudo felis node allow-peer <worker-ip>"] },
    { key: "node_control_cluster_step_token", commands: ["sudo felis node token --ttl 30m --out /root/worker.token"] },
    {
      key: "node_control_cluster_step_join",
      commands: [
        workerInstall,
        "sudo felis node join --server https://<controller-ip>:6443 --token-file /root/worker.token",
      ],
    },
    { key: "node_control_cluster_step_cleanup", commands: ["sudo rm -f /root/worker.token"] },
    rerunStep(build),
    { key: "node_control_cluster_step_approve", commands: [] },
  ];
}

function Command({ children }: { children: string }) {
  return (
    <pre className="overflow-x-auto rounded-md bg-muted px-3 py-2 font-mono text-xs">
      <code>{children}</code>
    </pre>
  );
}

export function ClusterJoinSteps({ runbook }: { runbook: string }) {
  const { t } = useTranslation("admin");
  const build = useConfig()?.build;
  const workerInstall = build?.dev ? `${WORKER_INSTALL} --dev` : WORKER_INSTALL;
  return (
    <section aria-labelledby="cluster-join-title" className="space-y-3 rounded-lg border border-border p-4">
      <h3 id="cluster-join-title" className="text-sm font-medium">{t("node_control_cluster_title")}</h3>
      <ol className="list-decimal space-y-3 pl-5 text-sm leading-relaxed">
        {joinSteps(workerInstall, build).map((step) => (
          <li key={step.key} className="space-y-1.5">
            <p>{t(step.key)}</p>
            {step.noteKey && <p className="text-muted-foreground">{t(step.noteKey)}</p>}
            {step.commands.map((command) => (
              <Command key={command}>{command}</Command>
            ))}
          </li>
        ))}
      </ol>
      <div id={CLUSTER_UPGRADE_ID} className="space-y-1.5 border-t border-border pt-3">
        <h3 className="text-sm font-medium">{t("node_control_cluster_upgrade_title")}</h3>
        <p className="text-sm leading-relaxed text-muted-foreground">{t("node_control_cluster_upgrade")}</p>
        <Command>{workerInstall}</Command>
      </div>
      <Button asChild variant="outline" size="sm">
        <a href={`${runbook}#add-workers`} target="_blank" rel="noopener noreferrer">{t("platform_distribution_runbook")}</a>
      </Button>
    </section>
  );
}
