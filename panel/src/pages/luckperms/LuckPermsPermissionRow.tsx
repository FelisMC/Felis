import { Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { TableCell, TableRow } from "@/components/ui/table";
import type { LuckPermsEntry } from "@/lib/types";

function ValueBadge({ value }: { value?: boolean }) {
  const { t } = useTranslation("servers");
  if (value === undefined) {
    return <Badge variant="muted">{t("luckperms_value_unknown")}</Badge>;
  }
  return (
    <Badge variant={value ? "success" : "destructive"} className="font-mono">
      {value ? "TRUE" : "FALSE"}
    </Badge>
  );
}

export function LuckPermsPermissionRow({
  entry,
  submitting,
  onRemove,
}: {
  entry: LuckPermsEntry;
  submitting: boolean;
  onRemove: () => void;
}) {
  const { t } = useTranslation("servers");
  const scopes = [entry.world, entry.contexts].filter((scope) => scope !== undefined);

  return (
    <TableRow>
      <TableCell className="break-all font-mono font-medium text-foreground">
        {entry.node}
        {entry.temporary && (
          <Badge variant="info" className="ml-2 font-sans">
            {t("luckperms_temporary")}
          </Badge>
        )}
      </TableCell>
      <TableCell className="text-center">
        <ValueBadge value={entry.value} />
      </TableCell>
      <TableCell>
        <div className="flex flex-wrap gap-1">
          {scopes.map((scope) => (
            <Badge key={scope} variant="muted" className="break-all font-mono">
              {scope}
            </Badge>
          ))}
          {scopes.length === 0 && <span className="italic text-muted-foreground">{t("luckperms_global")}</span>}
        </div>
      </TableCell>
      <TableCell className="text-center">
        {entry.contexts ? (
          <span className="text-[11px] text-muted-foreground">{t("luckperms_console_only")}</span>
        ) : (
          <Button
            variant="ghost"
            size="icon-sm"
            disabled={submitting}
            onClick={onRemove}
            aria-label={t("luckperms_remove_perm", { node: entry.node })}
            title={t("luckperms_remove_perm", { node: entry.node })}
            className="hover:text-destructive"
          >
            <Trash2 />
          </Button>
        )}
      </TableCell>
    </TableRow>
  );
}
