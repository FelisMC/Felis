import type { ReactNode } from "react";
import { AlertTriangle, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AssignServerDialog } from "@/components/AssignServerDialog";
import { ImageSelect } from "@/components/ImageSelect";
import { RetryNote } from "@/components/RetryNote";
import { SegmentedControl } from "@/components/SegmentedControl";
import { SoftwareIdentity } from "@/components/SoftwareIdentity";
import { EulaCheckbox, SoftwarePicker } from "@/components/SoftwarePicker";
import type { SoftwareChoice } from "@/components/software.utils";
import { Button } from "@/components/ui/button";
import { Callout } from "@/components/ui/callout";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { humanizeError } from "@/lib/api";
import { splitImageRef } from "@/lib/format";
import { DISPLAY_NAME_MAX } from "@/lib/naming";
import { MAX_SERVER_TAGS, MAX_SERVER_TAG_LENGTH } from "@/lib/tags";
import type { ServerSoftware, WhitelistImage } from "@/lib/types";
import { cn } from "@/lib/utils";
import { choiceOf, softwareSummary, type EditServerForm } from "./config.utils";
import { ImageLabel, SettingRow, SettingsSection } from "./SettingsLayout";

function imagePlaceholderKey(loading: boolean, hasImages: boolean) {
  if (loading) return "create_server_image_loading";
  return hasImages ? "create_server_image_choose" : "create_server_image_none";
}

function ChangeConfirm({
  warning,
  confirm,
  checked,
  onCheckedChange,
}: {
  warning: string;
  confirm: string;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
}) {
  return (
    <Callout tone="warning">
      <p className="flex items-start gap-1.5">
        <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />
        {warning}
      </p>
      <label className="flex cursor-pointer items-center gap-2 font-medium text-foreground">
        <Checkbox className="mt-0.5" checked={checked} onChange={(e) => onCheckedChange(e.target.checked)} />
        {confirm}
      </label>
    </Callout>
  );
}

export function GeneralAndSoftwareSection({
  serverName,
  systemService,
  admin,
  showOwner,
  ownerLabel,
  ownerName,
  currentDisplayName,
  assignOpen,
  onAssignOpenChange,
  onAssigned,
  form,
  onSetField,
  tagDraft,
  onChangeTagDraft,
  onAddPendingTag,
  pendingTag,
  tagError,
  runContent,
  canEditImage,
  source,
  onSourceChange,
  onChangingSoftwareChange,
  currentSoftware,
  legacyForwarding,
  pickingSoftware,
  software,
  onSoftwareChange,
  jarFile,
  onJarFileChange,
  softwareIncomplete,
  softwareMoves,
  softwareConfirmed,
  onSoftwareConfirmedChange,
  eula,
  onEulaChange,
  currentImage,
  pinnedBuild,
  imagesLoading,
  imagesError,
  onRetryImages,
  enabledImages,
  imageChanged,
  imageConfirmed,
  onImageConfirmedChange,
}: {
  serverName: string;
  systemService: boolean;
  admin: boolean;
  showOwner: boolean;
  ownerLabel: string;
  ownerName: string;
  currentDisplayName: string;
  assignOpen: boolean;
  onAssignOpenChange: (open: boolean) => void;
  onAssigned: () => void;
  form: EditServerForm;
  onSetField: <K extends keyof EditServerForm>(key: K, value: EditServerForm[K]) => void;
  tagDraft: string;
  onChangeTagDraft: (value: string, composing: boolean) => void;
  onAddPendingTag: () => void;
  pendingTag: string;
  tagError: string | null;
  /** The row of a program; it takes the place of the software and the image. */
  runContent?: ReactNode;
  canEditImage: boolean;
  source: "software" | "image";
  onSourceChange: (next: "software" | "image") => void;
  onChangingSoftwareChange: (next: boolean) => void;
  currentSoftware?: ServerSoftware;
  legacyForwarding: boolean;
  pickingSoftware: boolean;
  software: SoftwareChoice;
  onSoftwareChange: (next: SoftwareChoice) => void;
  jarFile: File | null;
  onJarFileChange: (file: File | null) => void;
  softwareIncomplete: boolean;
  softwareMoves: boolean;
  softwareConfirmed: boolean;
  onSoftwareConfirmedChange: (checked: boolean) => void;
  eula: boolean;
  onEulaChange: (checked: boolean) => void;
  currentImage: string;
  pinnedBuild: string;
  imagesLoading: boolean;
  imagesError: unknown;
  onRetryImages: () => void;
  enabledImages: WhitelistImage[];
  imageChanged: boolean;
  imageConfirmed: boolean;
  onImageConfirmedChange: (checked: boolean) => void;
}) {
  const { t } = useTranslation("servers");

  function dropSoftwareChoice() {
    onChangingSoftwareChange(false);
    onSoftwareChange(choiceOf(currentSoftware));
    onJarFileChange(null);
  }

  function renderSoftwareControl() {
    if (pickingSoftware) {
      return (
        <div className="grid gap-3 rounded-md border border-border p-3">
          <SoftwarePicker
            idPrefix="es-sw"
            value={software}
            onChange={onSoftwareChange}
            jarFile={jarFile}
            onJarFile={onJarFileChange}
            jarServer={serverName}
          />
          {softwareIncomplete && <p className="text-xs text-muted-foreground">{t("edit_server_software_incomplete")}</p>}
          {softwareMoves && (
            <ChangeConfirm
              warning={t("edit_server_software_warning")}
              confirm={t("edit_server_software_confirm")}
              checked={softwareConfirmed}
              onCheckedChange={onSoftwareConfirmedChange}
            />
          )}
          {!currentSoftware && <EulaCheckbox checked={eula} onChange={onEulaChange} />}
          {(currentSoftware || !admin) && (
            <Button
              variant="outline"
              size="sm"
              className="justify-self-start"
              onClick={() => {
                dropSoftwareChoice();
                if (!currentSoftware) onSourceChange("image");
              }}
            >
              {t("edit_server_software_cancel")}
            </Button>
          )}
        </div>
      );
    }
    return (
      <div className="grid gap-2">
        <div className="flex items-center justify-between gap-3 lg:justify-end">
          <span className="min-w-0 text-sm">
            {currentSoftware
              ? t("edit_server_software_current", { summary: softwareSummary(t, currentSoftware), java: currentSoftware.java })
              : t("edit_server_software_image", { image: splitImageRef(currentImage).tag || currentImage })}
          </span>
          <Button
            variant="outline"
            size="sm"
            className="shrink-0"
            onClick={() => {
              onSourceChange("software");
              onChangingSoftwareChange(true);
            }}
          >
            {t(currentSoftware ? "edit_server_software_change" : "edit_server_software_switch")}
          </Button>
        </div>
        {currentSoftware && <SoftwareIdentity software={currentSoftware} legacyForwarding={legacyForwarding} />}
      </div>
    );
  }

  return (
    <>
      <SettingsSection title={t("settings_section_general")}>
        <SettingRow
          label={t("settings_display_name")}
          hint={t("settings_display_name_hint", { name: serverName })}
          htmlFor="es-display"
        >
          <Input
            id="es-display"
            placeholder={serverName}
            maxLength={DISPLAY_NAME_MAX}
            value={form.displayName}
            onChange={(e) => onSetField("displayName", e.target.value)}
          />
        </SettingRow>

        {!systemService && (
          <SettingRow
            label={t("edit_server_tags")}
            htmlFor="es-tags"
            hint={
              <span id="es-tags-hint" className={tagError ? "text-destructive" : undefined}>
                {tagError
                  ? t(`edit_server_tags_${tagError}`, { length: MAX_SERVER_TAG_LENGTH, max: MAX_SERVER_TAGS })
                  : t("edit_server_tags_hint", { length: MAX_SERVER_TAG_LENGTH, max: MAX_SERVER_TAGS })}
              </span>
            }
          >
            <div className="grid gap-2">
              {form.tags.length > 0 && (
                <ul aria-label={t("tags_label")} className="flex flex-wrap gap-1.5">
                  {form.tags.map((tag) => (
                    <li
                      key={tag}
                      className="inline-flex max-w-full items-center gap-1 rounded-full border border-border bg-muted/50 py-0.5 pl-2.5 pr-1 text-xs"
                    >
                      <span className="truncate">{tag}</span>
                      <button
                        type="button"
                        aria-label={t("edit_server_tag_remove", { tag })}
                        onClick={() => onSetField("tags", form.tags.filter((other) => other !== tag))}
                        className={cn(
                          "shrink-0 rounded-full p-0.5 text-muted-foreground transition-colors",
                          "hover:bg-accent hover:text-foreground focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring",
                        )}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </li>
                  ))}
                </ul>
              )}
              <div className="flex gap-2">
                <Input
                  id="es-tags"
                  placeholder={t("edit_server_tags_placeholder")}
                  value={tagDraft}
                  autoComplete="off"
                  onChange={(e) => onChangeTagDraft(e.target.value, (e.nativeEvent as InputEvent).isComposing)}
                  onCompositionEnd={(e) => onChangeTagDraft(e.currentTarget.value, false)}
                  onKeyDown={(e) => {
                    if (e.key !== "Enter") return;
                    e.preventDefault();
                    if (!e.nativeEvent.isComposing) onAddPendingTag();
                  }}
                  aria-invalid={tagError !== null}
                  aria-describedby="es-tags-hint"
                />
                <Button
                  type="button"
                  variant="outline"
                  disabled={pendingTag === "" || tagError !== null}
                  onClick={onAddPendingTag}
                >
                  {t("edit_server_tags_add")}
                </Button>
              </div>
            </div>
          </SettingRow>
        )}

        {showOwner && (
          <SettingRow label={t("edit_server_owner")} hint={t("settings_owner_hint")}>
            <div className="flex items-center justify-between gap-2 lg:justify-end">
              <span className="truncate text-sm font-medium">{ownerLabel}</span>
              <Button type="button" variant="outline" size="sm" onClick={() => onAssignOpenChange(true)}>
                {t("edit_server_owner_change")}
              </Button>
            </div>
            <AssignServerDialog
              open={assignOpen}
              onOpenChange={onAssignOpenChange}
              server={{ name: serverName, label: currentDisplayName || serverName, owner: ownerName }}
              onAssigned={onAssigned}
            />
          </SettingRow>
        )}
      </SettingsSection>

      <SettingsSection title={t("settings_section_software")}>
        {runContent}
        {canEditImage && !systemService && (
          <SettingRow label={t("create_server_source")} hint={t("settings_source_hint")}>
            <div className="flex lg:justify-end">
              <SegmentedControl
                label={t("create_server_source")}
                value={source}
                onChange={(k) => {
                  onSourceChange(k);
                  dropSoftwareChoice();
                }}
                segments={[
                  { key: "software", label: t("software_source_software") },
                  { key: "image", label: t("software_source_image") },
                ]}
              />
            </div>
          </SettingRow>
        )}

        {systemService && !canEditImage && (
          <SettingRow label={t("create_server_image")}>
            <p className="text-sm lg:text-right">
              <ImageLabel imageRef={currentImage} />
            </p>
          </SettingRow>
        )}
        {!runContent && !systemService && (source === "software" || !canEditImage) && (
          <SettingRow label={t("edit_server_software")} hint={t("settings_software_hint")} block={pickingSoftware}>
            {renderSoftwareControl()}
          </SettingRow>
        )}
        {canEditImage && (systemService || source === "image") && (
          <SettingRow
            label={t("create_server_image")}
            htmlFor="edit-server-image"
            hint={!imageChanged && pinnedBuild ? t("edit_server_image_pinned_hint", { id: pinnedBuild }) : undefined}
          >
            <div className="grid gap-2">
              <ImageSelect
                id="edit-server-image"
                value={form.image}
                entries={enabledImages.map((img) => img.image_ref)}
                current={currentImage}
                placeholder={t(imagePlaceholderKey(imagesLoading, enabledImages.length > 0))}
                onChange={(v) => onSetField("image", v)}
              />
              {!!imagesError && (
                <RetryNote message={t("create_server_image_failed", { reason: humanizeError(imagesError) })} onRetry={onRetryImages} />
              )}
              {imageChanged && (
                <ChangeConfirm
                  warning={t("edit_server_image_warning")}
                  confirm={t("edit_server_image_confirm")}
                  checked={imageConfirmed}
                  onCheckedChange={onImageConfirmedChange}
                />
              )}
            </div>
          </SettingRow>
        )}
      </SettingsSection>
    </>
  );
}
