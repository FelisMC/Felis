import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";

export function ExportProgress({ packing = false }: { packing?: boolean }) {
  const { t } = useTranslation("backups");
  return (
    <div
      role="status"
      className="flex items-center gap-2 rounded-md border border-sky-500/20 bg-sky-500/10 p-3 text-sm text-sky-600 dark:text-sky-400"
    >
      <Loader2 className="h-4 w-4 shrink-0 animate-spin" />
      <p>{t(packing ? "export_progress_world" : "export_progress_backup")}</p>
    </div>
  );
}
