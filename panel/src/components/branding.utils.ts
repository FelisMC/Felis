import type { BrandingImageKind } from "@/lib/types";

const NAME_MAX = 40;
const NOTICE_MAX = 1000;
export const IMAGE_TYPES = ["image/png", "image/webp"];
const IMAGE_MAX_BYTES: Record<BrandingImageKind, number> = { logo: 256 << 10, background: 2 << 20 };

const CONTROL = /[\u0000-\u001F\u007F-\u009F]/;
const CONTROL_BESIDES_LINE_BREAKS = /[\u0000-\u0009\u000B\u000C\u000E-\u001F\u007F-\u009F]/;

const characters = (text: string) => [...text].length;

export function brandingNameValid(name: string): boolean {
  return characters(name) <= NAME_MAX && !CONTROL.test(name);
}

/** noticeStatus names the admin copy key shown under the notice field, with the character count it carries. */
export function noticeStatus(notice: string): { valid: boolean; key: string; n?: number } {
  if (CONTROL_BESIDES_LINE_BREAKS.test(notice)) return { valid: false, key: "branding_notice_control" };
  const left = NOTICE_MAX - characters(notice);
  if (left < 0) return { valid: false, key: "branding_notice_over", n: -left };
  return { valid: true, key: "branding_notice_remaining", n: left };
}

/** brandingImageProblem names the admin copy key refusing an image before upload, or null when it may go up. */
export function brandingImageProblem(kind: BrandingImageKind, file: File): string | null {
  if (!IMAGE_TYPES.includes(file.type)) return "branding_image_type";
  return file.size > IMAGE_MAX_BYTES[kind] ? `branding_${kind}_too_large` : null;
}
