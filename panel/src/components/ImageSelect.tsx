import { useState } from "react";
import { useTranslation } from "react-i18next";
import { entryOf, wildcardRepo } from "@/components/image.utils";
import { ImageLabel } from "@/components/server-config/SettingsLayout";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";

interface ImageSelectProps {
  id: string;
  value: string;
  /** Enabled whitelist entries. */
  entries: string[];
  /** The image in use, offered even when the whitelist no longer lists it. */
  current?: string;
  placeholder: string;
  onChange: (next: string) => void;
}

export function ImageSelect({ id, value, entries, current = "", placeholder, onChange }: ImageSelectProps) {
  const { t } = useTranslation("servers");
  const [picked, setPicked] = useState("");
  const pickedRepo = wildcardRepo(picked);
  const typingTag = pickedRepo !== null && value.startsWith(`${pickedRepo}:`);

  function selectedItem(): string {
    if (typingTag) return picked;
    if (value === current) return value;
    return entryOf(value, entries) ?? value;
  }

  const item = selectedItem();
  const repo = wildcardRepo(item);
  const unlisted = [...new Set([current, item])].filter((ref) => ref !== "" && !entries.includes(ref));

  function pick(entry: string) {
    const entryRepo = wildcardRepo(entry);
    setPicked(entry);
    onChange(entryRepo === null ? entry : `${entryRepo}:`);
  }

  return (
    <div className="grid gap-2">
      <Select value={item} onValueChange={pick}>
        <SelectTrigger id={id}>
          <SelectValue placeholder={placeholder} />
        </SelectTrigger>
        <SelectContent>
          {[...unlisted, ...entries].map((ref) => (
            <SelectItem key={ref} value={ref}>
              <ImageLabel imageRef={ref} />
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {repo !== null && (
        <div className="grid gap-1.5">
          <Label htmlFor={`${id}-tag`}>{t("create_server_image_tag")}</Label>
          <Input
            id={`${id}-tag`}
            value={value.slice(repo.length + 1)}
            onChange={(e) => onChange(`${repo}:${e.target.value.trim()}`)}
            aria-describedby={`${id}-tag-hint`}
            autoComplete="off"
            spellCheck={false}
          />
          <p id={`${id}-tag-hint`} className="text-xs text-muted-foreground">
            {t("create_server_image_tag_hint")}
          </p>
        </div>
      )}
    </div>
  );
}
