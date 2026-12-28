import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";

export function DocsLink({ className }: { className?: string }) {
  const { t, i18n } = useTranslation("common");
  return (
    <a
      href={`https://docs.felismc.com${i18n.language.startsWith("zh") ? "" : "/en"}/`}
      target="_blank"
      rel="noopener noreferrer"
      className={cn(
        "text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring",
        className,
      )}
    >
      {t("documentation")}
    </a>
  );
}
