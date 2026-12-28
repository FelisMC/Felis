import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { ImageSelect } from "@/components/ImageSelect";
import { SegmentedControl } from "@/components/SegmentedControl";
import { SoftwarePicker } from "@/components/SoftwarePicker";
import type { SoftwareChoice } from "@/components/software.utils";
import { humanizeError } from "@/lib/api";

interface ServerSourceFieldProps {
  canUseImages: boolean;
  source: "software" | "image";
  software: SoftwareChoice;
  disabled: boolean;
  jarFile: File | null;
  image: string;
  enabledImages: { image_ref: string }[];
  imagesLoading: boolean;
  imagesError: unknown;
  onSourceChange: (next: "software" | "image") => void;
  onSoftwareChange: (next: SoftwareChoice) => void;
  onJarFileChange: (file: File | null) => void;
  onImageChange: (next: string) => void;
  onRetryImages: () => void;
}

export function ServerSourceField({
  canUseImages,
  source,
  software,
  disabled,
  jarFile,
  image,
  enabledImages,
  imagesLoading,
  imagesError,
  onSourceChange,
  onSoftwareChange,
  onJarFileChange,
  onImageChange,
  onRetryImages,
}: ServerSourceFieldProps) {
  const { t, i18n } = useTranslation("servers");
  const useSoftware = !canUseImages || source === "software";
  const modpackSteps = `https://docs.felismc.com${i18n.language.startsWith("zh") ? "" : "/en"}/guide/plugins#modpacks`;

  function imagePlaceholder(): string {
    if (imagesLoading) return t("create_server_image_loading");
    if (imagesError) return t("create_server_image_unavailable");
    return enabledImages.length ? t("create_server_image_choose") : t("create_server_image_none");
  }

  return (
    <>
      {canUseImages && (
        <SegmentedControl
          label={t("create_server_source")}
          value={source}
          onChange={onSourceChange}
          segments={[
            { key: "software", label: t("software_source_software") },
            { key: "image", label: t("software_source_image") },
          ]}
        />
      )}

      {useSoftware ? (
        <>
          <SoftwarePicker
            idPrefix="cs-sw"
            value={software}
            onChange={onSoftwareChange}
            disabled={disabled}
            jarFile={jarFile}
            onJarFile={onJarFileChange}
            recommended="paper"
          />
          <p className="text-xs text-muted-foreground">
            {t("create_server_modpack_hint")}{" "}
            <a href={modpackSteps} target="_blank" rel="noopener noreferrer" className="text-primary underline-offset-2 hover:underline">
              {t("create_server_modpack_link")}
            </a>
          </p>
        </>
      ) : (
        <div className="grid gap-2">
          <Label htmlFor="create-server-image">{t("create_server_image")}</Label>
          <ImageSelect
            id="create-server-image"
            value={image}
            entries={enabledImages.map((img) => img.image_ref)}
            placeholder={imagePlaceholder()}
            onChange={onImageChange}
          />
          {!!imagesError && (
            <div role="alert" className="flex items-center justify-between gap-3 text-xs text-destructive">
              <span>{t("create_server_image_failed", { reason: humanizeError(imagesError) })}</span>
              <Button variant="outline" size="sm" className="shrink-0" onClick={onRetryImages}>
                {t("common:try_again")}
              </Button>
            </div>
          )}
        </div>
      )}
    </>
  );
}
