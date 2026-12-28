import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { GiBInput } from "@/components/GiBInput";
import { policyOptions } from "@/components/server-config/config.utils";
import type { AutostartPolicy } from "@/lib/types";
import { cn } from "@/lib/utils";
import {
  formatCores,
  formatLeftGiB,
  resolveMemoryToneClass,
  type CpuLimitState,
  type ResourceIssue,
} from "./createServer.utils";

interface ServerResourcesFieldsProps {
  cpu: CpuLimitState | null;
  memory: string;
  storage: string;
  autostartPolicy: AutostartPolicy;
  memoryLeft: number;
  storageLeft: number;
  freeBytes: number | null;
  freeMB: number;
  memoryIssue: ResourceIssue;
  storageIssue: ResourceIssue;
  overFree: boolean;
  onCpuChange: (next: string) => void;
  onMemoryChange: (next: string) => void;
  onStorageChange: (next: string) => void;
  onPolicyChange: (next: AutostartPolicy) => void;
}

function CpuLimitField({ cpu, onChange }: { cpu: CpuLimitState; onChange: (next: string) => void }) {
  const { t } = useTranslation("servers");

  function hintText(): string {
    if (cpu.issue === "invalid") return t("create_server_cpu_invalid");
    if (cpu.leftMilli === null) return t("create_server_cpu_hint_optional");
    const left = formatCores(cpu.leftMilli);
    if (cpu.issue === "quota") return t("create_server_cpu_over_quota", { left });
    return t("create_server_cpu_hint_left", { left });
  }

  return (
    <div className="grid content-start gap-2">
      <Label htmlFor="create-server-cpu">{t("create_server_cpu")}</Label>
      <Input
        id="create-server-cpu"
        inputMode="decimal"
        value={cpu.value}
        onChange={(e) => onChange(e.target.value)}
        aria-invalid={cpu.issue !== null || undefined}
        aria-describedby="create-server-cpu-hint"
      />
      <p id="create-server-cpu-hint" className={cn("text-xs", cpu.issue ? "text-destructive" : "text-muted-foreground")}>
        {hintText()}
      </p>
    </div>
  );
}

export function ServerResourcesFields({
  cpu,
  memory,
  storage,
  autostartPolicy,
  memoryLeft,
  storageLeft,
  freeBytes,
  freeMB,
  memoryIssue,
  storageIssue,
  overFree,
  onCpuChange,
  onMemoryChange,
  onStorageChange,
  onPolicyChange,
}: ServerResourcesFieldsProps) {
  const { t } = useTranslation("servers");
  const policies = policyOptions(t);

  function memoryHintText(): string {
    if (memoryIssue === "invalid") return t("create_server_memory_invalid");
    if (memoryIssue === "quota") return t("create_server_over_quota", { left: formatLeftGiB(memoryLeft) });
    if (overFree) return t("create_server_memory_over_free", { free: formatLeftGiB(freeMB) });
    if (freeBytes !== null) return t("create_server_memory_hint_free", { free: formatLeftGiB(freeMB) });
    if (memoryLeft !== Infinity) return t("create_server_memory_hint_left", { left: formatLeftGiB(memoryLeft) });
    return t("create_server_memory_hint");
  }

  function storageHintText(): string {
    if (storageIssue === "invalid") return t("create_server_storage_invalid");
    if (storageIssue === "quota") return t("create_server_over_quota", { left: formatLeftGiB(storageLeft) });
    if (storageLeft !== Infinity) return t("create_server_storage_hint_left", { left: formatLeftGiB(storageLeft) });
    return t("create_server_storage_hint");
  }

  return (
    <>
      <div className="grid gap-4 sm:grid-cols-2">
        <div className="grid content-start gap-2">
          <Label htmlFor="create-server-memory">{t("create_server_memory")}</Label>
          <GiBInput
            id="create-server-memory"
            value={memory}
            onChange={onMemoryChange}
            invalid={!!memory && memoryIssue !== null}
            describedBy="create-server-memory-hint"
          />
          <p id="create-server-memory-hint" className={cn("text-xs", resolveMemoryToneClass(memoryIssue, overFree))}>
            {memoryHintText()}
          </p>
        </div>
        <div className="grid content-start gap-2">
          <Label htmlFor="create-server-storage">{t("create_server_storage")}</Label>
          <GiBInput
            id="create-server-storage"
            value={storage}
            onChange={onStorageChange}
            invalid={!!storage && storageIssue !== null}
            describedBy="create-server-storage-hint"
          />
          <p
            id="create-server-storage-hint"
            className={storageIssue ? "text-xs text-destructive" : "text-xs text-muted-foreground"}
          >
            {storageHintText()}
          </p>
        </div>
        {cpu && <CpuLimitField cpu={cpu} onChange={onCpuChange} />}
      </div>

      <div className="grid gap-2">
        <Label htmlFor="create-server-policy">{t("create_server_policy")}</Label>
        <Select value={autostartPolicy} onValueChange={(v) => onPolicyChange(v as AutostartPolicy)}>
          <SelectTrigger id="create-server-policy" aria-describedby="create-server-policy-hint">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {policies.map((p) => (
              <SelectItem key={p.value} value={p.value}>
                {p.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <p id="create-server-policy-hint" className="text-xs text-muted-foreground">
          {t(autostartPolicy === "ownerOnly" ? "create_server_policy_hint_owner" : "create_server_policy_hint")}
          {autostartPolicy === "allowlist" && (
            <span className="mt-1 block">{t("create_server_policy_hint_allowlist")}</span>
          )}
        </p>
      </div>
    </>
  );
}
