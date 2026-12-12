import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";

const steps: { key: string; commands: string[] }[] = [
  { key: "node_control_cluster_step_allow", commands: ["sudo felis node allow-peer <worker-ip>"] },
  { key: "node_control_cluster_step_token", commands: ["sudo felis node token --out /root/worker.token"] },
  {
    key: "node_control_cluster_step_join",
    commands: [
      "curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --worker",
      "sudo felis node join --server https://<controller-ip>:6443 --token-file /root/worker.token",
    ],
  },
  { key: "node_control_cluster_step_rerun", commands: [] },
  { key: "node_control_cluster_step_approve", commands: [] },
];

export function ClusterJoinSteps({ runbook }: { runbook: string }) {
  const { t } = useTranslation("admin");
  return (
    <section aria-labelledby="cluster-join-title" className="space-y-3 rounded-lg border border-border p-4">
      <h3 id="cluster-join-title" className="text-sm font-medium">{t("node_control_cluster_title")}</h3>
      <ol className="list-decimal space-y-3 pl-5 text-sm leading-relaxed">
        {steps.map((step) => (
          <li key={step.key} className="space-y-1.5">
            <p>{t(step.key)}</p>
            {step.commands.map((command) => (
              <pre key={command} className="overflow-x-auto rounded-md bg-muted px-3 py-2 font-mono text-xs">
                <code>{command}</code>
              </pre>
            ))}
          </li>
        ))}
      </ol>
      <p className="text-sm leading-relaxed text-muted-foreground">{t("node_control_cluster_upgrade")}</p>
      <Button asChild variant="outline" size="sm">
        <a href={`${runbook}#add-workers`} target="_blank" rel="noopener noreferrer">{t("platform_distribution_runbook")}</a>
      </Button>
    </section>
  );
}
