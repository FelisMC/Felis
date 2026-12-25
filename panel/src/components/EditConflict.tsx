import { RefreshCw, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";

/** EditConflict offers the two ways out of an edit whose stored version changed meanwhile. */
export function EditConflict({
  title,
  body,
  busy,
  valid,
  onLoadLatest,
  onOverwrite,
}: {
  title: string;
  body: string;
  busy: boolean;
  valid: boolean;
  onLoadLatest: () => void;
  onOverwrite: () => void;
}) {
  const { t } = useTranslation("files");
  return (
    <Callout tone="warning">
      <p className="font-medium">{title}</p>
      <p>{body}</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="outline" disabled={busy} onClick={onLoadLatest}>
          <RefreshCw className="h-4 w-4" />
          {t("conflict_reload")}
        </Button>
        <Button size="sm" variant="destructive" disabled={busy || !valid} onClick={onOverwrite}>
          <Save className="h-4 w-4" />
          {t("conflict_overwrite")}
        </Button>
      </div>
    </Callout>
  );
}
