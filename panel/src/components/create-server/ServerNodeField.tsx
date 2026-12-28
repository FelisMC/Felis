import { useTranslation } from "react-i18next";
import { InlineError } from "@/components/MessageLine";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { humanizeError } from "@/lib/api";
import type { ExecutionNode } from "@/lib/types";

interface ServerNodeFieldProps {
  nodeName: string;
  workers: ExecutionNode[];
  loading: boolean;
  error: unknown;
  onChange: (nodeName: string) => void;
}

export function ServerNodeField({ nodeName, workers, loading, error, onChange }: ServerNodeFieldProps) {
  const { t } = useTranslation("servers");
  return (
    <div className="grid gap-2">
      <Label htmlFor="cs-node">{t("node")}</Label>
      <Select value={nodeName} onValueChange={onChange}>
        <SelectTrigger id="cs-node"><SelectValue placeholder={t("node_choose")} /></SelectTrigger>
        <SelectContent>
          {workers.map((n) => <SelectItem key={n.name} value={n.name}>{n.name}</SelectItem>)}
        </SelectContent>
      </Select>
      {!!error && <InlineError message={humanizeError(error)} />}
      {!loading && !error && workers.length === 0 && (
        <p className="text-xs text-muted-foreground">{t("node_none")}</p>
      )}
    </div>
  );
}
