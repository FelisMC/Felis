import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api } from "@/lib/api";
import type { ActionMessage } from "@/lib/hooks";
import type { ExportTarget } from "./BackupRow";
import { deliverExport, exportErrorText } from "./backupDownload";

export function useArchiveDownload(onMessage: (message: ActionMessage | null) => void) {
  const { t } = useTranslation("backups");
  const [exporting, setExporting] = useState<ExportTarget | null>(null);
  // The ref blocks a second click before the disabled buttons are rendered.
  const running = useRef(false);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  async function download(id: string) {
    if (running.current) return;
    running.current = true;
    setExporting({ kind: "backup", id });
    onMessage(null);
    try {
      const ticket = await api.startArchiveExport(id);
      if (await deliverExport(t, ticket, () => alive.current)) {
        onMessage({ kind: "success", text: t("export_started_backup", { filename: ticket.filename }) });
      }
    } catch (e) {
      if (alive.current) onMessage({ kind: "error", text: exportErrorText(t, e) });
    } finally {
      running.current = false;
      if (alive.current) setExporting(null);
    }
  }

  return { exporting, download };
}
