import { useTranslation } from "react-i18next";
import { auditActionLabel, auditTargetUser } from "@/lib/auditLabels";
import { formatAbsolute } from "@/lib/format";
import type { AuditEntry } from "@/lib/types";
import { cn } from "@/lib/utils";

interface Props {
  entries: AuditEntry[];
  onOpen?: (entry: AuditEntry) => void;
}

// Below md each row is a card: the table elements turn into blocks and the header row is hidden.
export function AuditTable({ entries, onOpen }: Props) {
  const { t, i18n } = useTranslation("admin");
  const head = "px-3.5 py-2 text-[11px] font-normal text-muted-foreground";
  const cell = "block md:table-cell md:px-3.5 md:py-2";
  return (
    <table className="block w-full text-xs md:table">
      <thead className="hidden md:table-header-group">
        <tr className="border-b border-border/60 bg-muted text-left">
          <th scope="col" className={head}>{t("audit_col_time")}</th>
          <th scope="col" className={head}>{t("audit_col_actor")}</th>
          <th scope="col" className={head}>{t("audit_col_action")}</th>
          <th scope="col" className={head}>{t("audit_col_server")}</th>
        </tr>
      </thead>
      <tbody className="block md:table-row-group">
        {entries.map((entry) => {
          const time = formatAbsolute(entry.created_at, i18n.language);
          const label = auditActionLabel(t, entry.action);
          const user = auditTargetUser(entry);
          return (
            <tr
              key={entry.id}
              onClick={onOpen && (() => onOpen(entry))}
              className={cn(
                "block space-y-0.5 border-b border-border/50 px-4 py-2.5 transition-colors duration-100 last:border-b-0 md:table-row md:space-y-0 md:p-0",
                onOpen && "cursor-pointer hover:bg-accent/50",
              )}
            >
              <td className={cn(cell, "font-mono text-[11.5px] text-muted-foreground tabular-nums md:whitespace-nowrap")}>
                {onOpen ? (
                  <button
                    type="button"
                    aria-label={t("audit_open_detail", { action: label, time })}
                    className="rounded-sm text-left hover:text-foreground focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40"
                  >
                    {time}
                  </button>
                ) : (
                  time
                )}
              </td>
              <td className={cn(cell, "break-all text-xs")}>
                <span className="text-[11px] text-muted-foreground md:hidden">{t("common:label_prefix", { label: t("audit_col_actor") })}</span>
                {entry.actor}
              </td>
              <td className={cn(cell, "break-all text-xs")}>
                <span className="font-medium text-foreground">{label}</span>
                {label !== entry.action && <span className="block font-mono text-[10.5px] text-muted-foreground">{entry.action}</span>}
              </td>
              <td className={cn(cell, "break-all text-xs text-muted-foreground")}>
                <span className="text-[11px] md:hidden">{t("common:label_prefix", { label: t("audit_col_server") })}</span>
                {user ?? entry.server_name ?? "—"}
                {user && <span className="block font-mono text-[10.5px]">{entry.server_name}</span>}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
