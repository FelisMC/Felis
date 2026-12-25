import { useRef, useState } from "react";
import { Loader2, Palette, Trash2, Upload } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { SettingToggleRow } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { brandingImageProblem, brandingNameValid, IMAGE_TYPES, noticeStatus } from "@/components/branding.utils";
import { MessageLine } from "@/components/MessageLine";
import { SettingsCard } from "@/components/SettingsCard";
import { api } from "@/lib/api";
import { useBranding, useRefreshBranding } from "@/lib/branding";
import { useAsyncAction, useSettingsDraft } from "@/lib/hooks";
import type { BrandingImageKind, BrandingSettings } from "@/lib/types";
import { cn } from "@/lib/utils";

const draftOf = ({ name, notice, show_powered_by }: BrandingSettings) => ({ name, notice, show_powered_by });

/** Keeps the revision the form was loaded with when the text changed since, so saving reports the conflict. */
function withImagesOf(next: BrandingSettings, before: BrandingSettings | null): BrandingSettings {
  if (!before || JSON.stringify(draftOf(next)) === JSON.stringify(draftOf(before))) return next;
  return { ...next, ...draftOf(before), revision: before.revision };
}

export function BrandingCard() {
  const { t } = useTranslation("admin");
  const live = useBranding();
  const refreshBranding = useRefreshBranding();
  const form = useSettingsDraft(api.getBrandingSettings, draftOf);
  const images = useAsyncAction();
  const [changing, setChanging] = useState<BrandingImageKind | null>(null);
  const { saved, draft, edit } = form;
  const nameValid = brandingNameValid(draft?.name ?? "");
  const notice = noticeStatus(draft?.notice ?? "");
  const disabled = form.disabled || images.busy;

  async function save() {
    const next = await form.save((d, { revision }) => api.setBrandingSettings({ ...d, revision }), t("branding_saved"));
    if (next) refreshBranding();
  }

  async function changeImage(kind: BrandingImageKind, change: () => Promise<BrandingSettings>, done: string) {
    setChanging(kind);
    const next = await images.run(change, t(done));
    setChanging(null);
    if (!next) return;
    form.setSaved((before) => withImagesOf(next, before));
    refreshBranding();
  }

  function upload(kind: BrandingImageKind, file: File) {
    const problem = brandingImageProblem(kind, file);
    if (problem) {
      images.setMessage({ kind: "error", text: t(problem) });
      return;
    }
    void changeImage(kind, () => api.uploadBrandingImage(kind, file), "branding_image_uploaded");
  }

  return (
    <SettingsCard
      icon={Palette}
      title={t("branding_title")}
      description={t("branding_description")}
      loadingText={t("branding_loading")}
      form={form}
      valid={nameValid && notice.valid && !images.busy}
      footnote={t("branding_live")}
      saveLabel={t("branding_save")}
      onSave={() => void save()}
      contentClassName="space-y-6"
    >
      <div className="space-y-2 md:max-w-sm">
        <Label htmlFor="branding-name">{t("branding_name_label")}</Label>
        <Input
          id="branding-name"
          value={draft?.name ?? ""}
          disabled={disabled}
          placeholder="Felis"
          autoComplete="off"
          aria-invalid={!nameValid}
          aria-describedby="branding-name-hint"
          onChange={(e) => edit({ name: e.target.value })}
        />
        <p id="branding-name-hint" className={cn("text-xs leading-relaxed", nameValid ? "text-muted-foreground" : "text-destructive")}>
          {t(nameValid ? "branding_name_hint" : "branding_name_invalid")}
        </p>
      </div>
      <div className="space-y-2">
        <Label htmlFor="branding-notice">{t("branding_notice_label")}</Label>
        <Textarea
          id="branding-notice"
          rows={4}
          value={draft?.notice ?? ""}
          disabled={disabled}
          aria-invalid={!notice.valid}
          aria-describedby="branding-notice-hint branding-notice-count"
          onChange={(e) => edit({ notice: e.target.value })}
        />
        <p id="branding-notice-hint" className="text-xs leading-relaxed text-muted-foreground">{t("branding_notice_hint")}</p>
        <p id="branding-notice-count" className={cn("text-xs", notice.valid ? "text-muted-foreground" : "text-destructive")}>
          {t(notice.key, { n: notice.n })}
        </p>
      </div>
      <SettingToggleRow
        id="branding-powered-by"
        label={t("branding_powered_by_label")}
        hint={t("branding_powered_by_hint")}
        className="border-t border-border pt-5"
        control={
          <Switch
            id="branding-powered-by"
            checked={draft?.show_powered_by ?? true}
            disabled={disabled}
            onCheckedChange={(checked) => edit({ show_powered_by: checked })}
          />
        }
      />
      <div className="grid gap-6 border-t border-border pt-5 md:grid-cols-2">
        {(["logo", "background"] as const).map((kind) => (
          <BrandingImage
            key={kind}
            kind={kind}
            present={saved?.[kind === "logo" ? "has_logo" : "has_background"] ?? false}
            preview={live[kind]}
            busy={changing === kind}
            disabled={disabled}
            onPick={(file) => upload(kind, file)}
            onRemove={() => void changeImage(kind, () => api.removeBrandingImage(kind), "branding_image_removed")}
          />
        ))}
      </div>
      <p className="text-xs leading-relaxed text-muted-foreground">{t("branding_images_note")}</p>
      {images.message && <MessageLine kind={images.message.kind} message={images.message.text} />}
    </SettingsCard>
  );
}

function BrandingImage({
  kind,
  present,
  preview,
  busy,
  disabled,
  onPick,
  onRemove,
}: {
  kind: BrandingImageKind;
  present: boolean;
  preview: string | null;
  busy: boolean;
  disabled: boolean;
  onPick: (file: File) => void;
  onRemove: () => void;
}) {
  const { t } = useTranslation("admin");
  const input = useRef<HTMLInputElement>(null);
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <p className="text-sm font-medium">{t(`branding_${kind}_label`)}</p>
        <Badge variant={present ? "default" : "muted"}>{t(present ? "branding_image_set" : "branding_image_unset")}</Badge>
      </div>
      {present && preview && (
        <div className="rounded-md border border-border bg-muted/40 p-3">
          <img
            src={preview}
            alt={t(`branding_${kind}_preview`)}
            className={kind === "logo" ? "h-16 w-auto max-w-full object-contain" : "h-32 w-full rounded object-cover"}
          />
        </div>
      )}
      <p className="text-xs leading-relaxed text-muted-foreground">{t(`branding_${kind}_hint`)}</p>
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" disabled={disabled} onClick={() => input.current?.click()}>
          {busy ? <Loader2 className="animate-spin" /> : <Upload />}
          {t(`branding_${kind}_upload`)}
        </Button>
        {present && (
          <Button variant="outline" disabled={disabled} onClick={onRemove}>
            <Trash2 />
            {t(`branding_${kind}_remove`)}
          </Button>
        )}
        <input
          ref={input}
          type="file"
          accept={IMAGE_TYPES.join(",")}
          hidden
          aria-label={t(`branding_${kind}_upload`)}
          onChange={(e) => {
            const file = e.target.files?.[0];
            e.target.value = "";
            if (file) onPick(file);
          }}
        />
      </div>
    </div>
  );
}
