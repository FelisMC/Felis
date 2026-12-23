import type { TFunction } from "i18next";
import type { WhitelistImage } from "@/lib/types";

export const PAGE_SIZE = 10;

export type ImageStatusFilter = "all" | "enabled" | "disabled";

// The image_whitelist.source values Felis writes itself (build.Source* in Go); any other shows as stored.
const SOURCE_KEYS: Record<string, string> = {
  built: "image_source_built",
  external: "image_source_external",
  recommended: "image_source_recommended",
};

export function sourceLabel(source: string, t: TFunction): string {
  const key = SOURCE_KEYS[source];
  return key ? t(key) : source;
}

export function filterImages(
  images: WhitelistImage[],
  search: string,
  status: ImageStatusFilter,
  t: TFunction,
): WhitelistImage[] {
  const query = search.trim().toLowerCase();
  return images.filter(
    (image) =>
      (status === "all" || image.enabled === (status === "enabled")) &&
      [image.image_ref, image.source, sourceLabel(image.source, t)].some((text) => text.toLowerCase().includes(query)),
  );
}
