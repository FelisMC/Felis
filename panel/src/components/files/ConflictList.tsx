import { useTranslation } from "react-i18next";
import type { FileOp } from "@/lib/types";

export function conflictCount(op: FileOp | null): number {
  return op?.error?.conflict_count ?? op?.error?.conflicts?.length ?? 0;
}

// ConflictList names the files an extraction would replace. The op carries the
// first ones and the full count; the rest are counted.
export function ConflictList({ op }: { op: FileOp | null }) {
  const { t } = useTranslation("files");
  const listed = op?.error?.conflicts ?? [];
  const more = conflictCount(op) - listed.length;
  if (listed.length === 0) return null;
  return (
    <div className="grid gap-2">
      <ul className="max-h-48 overflow-y-auto rounded-md border border-border bg-muted/30 px-3 py-2 font-mono text-xs">
        {listed.map((path) => (
          <li key={path} className="truncate py-0.5" title={path}>
            {path}
          </li>
        ))}
      </ul>
      {more > 0 && (
        <p className="text-xs text-muted-foreground">
          {t("unzip_conflicts_more", { count: more })}
        </p>
      )}
    </div>
  );
}
