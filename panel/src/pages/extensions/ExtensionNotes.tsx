import { useTranslation } from "react-i18next";
import type { ServerExtension, ServerSoftware } from "@/lib/types";
import { declaredLoaders, extensionFolder, loaderNames, loadProblem, platformManaged } from "@/pages/extensions/extensions.utils";

interface Props {
  entry: ServerExtension;
  software?: ServerSoftware;
  /** The plugin or mod that another enabled file provides too. */
  duplicate?: string;
}

/** ExtensionNotes explains why the server may skip or reject a file. */
export function ExtensionNotes({ entry, software, duplicate }: Props) {
  const { t } = useTranslation("servers");
  if (platformManaged(entry, software)) {
    return <p className="text-xs text-muted-foreground">{t("extensions_managed_hint")}</p>;
  }
  const problem = loadProblem(entry, software);
  return (
    <>
      {software && problem && (
        <p className="text-xs text-amber-700 dark:text-amber-300">
          {t(problem, {
            core: t(`software_type_${software.type}`),
            folder: `${extensionFolder(software)}/`,
            loaders: loaderNames(declaredLoaders(entry)),
          })}
        </p>
      )}
      {duplicate && <p className="text-xs text-amber-700 dark:text-amber-300">{t("extensions_duplicate", { name: duplicate })}</p>}
    </>
  );
}
