import { useTranslation } from "react-i18next";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { GiBInput } from "@/components/GiBInput";
import { policyOptions } from "@/components/server-config/config.utils";
import type { AutostartPolicy } from "@/lib/types";
import { cn } from "@/lib/utils";
import { formatLeftGiB, resolveMemoryToneClass, type ResourceIssue } from "./createServer.utils";

interface ServerResourcesFieldsProps {
  memory: string;
  storage: string;
  autostartPolicy: AutostartPolicy;
  teamMode: boolean;
  memoryLeft: number;
  storageLeft: number;
  freeBytes: number | null;
  freeMB: number;
  memoryIssue: ResourceIssue;
  storageIssue: ResourceIssue;
  overFree: boolean;
  onMemoryChange: (next: string) => void;
  onStorageChange: (next: string) => void;
  onPolicyChange: (next: AutostartPolicy) => void;
}

export function ServerResourcesFields({
  memory,
  storage,
  autostartPolicy,
  teamMode,
  memoryLeft,
  storageLeft,
  freeBytes,
  freeMB,
  memoryIssue,
  storageIssue,
  overFree,
  onMemoryChange,
  onStorageChange,
  onPolicyChange,
}: ServerResourcesFieldsProps) {
  const { t } = useTranslation("servers");
  const policies = policyOptions(t, teamMode);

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
      </div>

      <div className="grid gap-2">
        <Label htmlFor="create-server-policy">{t("create_server_policy")}</Label>
        <Select value={autostartPolicy} onValueChange={(v) => onPolicyChange(v as AutostartPolicy)}>
          <SelectTrigger id="create-server-policy">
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
      </div>
    </>
  );
}
