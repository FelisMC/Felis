import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";

export function RetryNote({ message, onRetry }: { message: string; onRetry: () => void }) {
  const { t } = useTranslation("common");
  return (
    <div role="alert" className="flex items-center justify-between gap-3 text-xs text-destructive">
      <span>{message}</span>
      <Button type="button" variant="outline" size="sm" className="shrink-0" onClick={onRetry}>
        {t("try_again")}
      </Button>
    </div>
  );
}
