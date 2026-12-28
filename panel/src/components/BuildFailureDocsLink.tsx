import { ExternalLink } from "lucide-react";
import { useTranslation } from "react-i18next";
import { buildFailureDocsUrl } from "@/lib/buildError";

export function BuildFailureDocsLink() {
  const { t, i18n } = useTranslation("admin");
  return (
    <a
      href={buildFailureDocsUrl(i18n.language)}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex items-center gap-1 text-[11px] font-medium text-primary hover:underline"
    >
      {t("build_error_help")}
      <ExternalLink className="h-3 w-3" aria-hidden="true" />
    </a>
  );
}
