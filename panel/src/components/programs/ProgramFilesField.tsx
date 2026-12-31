import { useRef } from "react";
import { FileIcon, Upload, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { formatBytes } from "@/lib/format";

interface ProgramFilesFieldProps {
  id: string;
  files: File[];
  onChange: (files: File[]) => void;
}

/** ProgramFilesField picks files that are uploaded once the program exists. */
export function ProgramFilesField({ id, files, onChange }: ProgramFilesFieldProps) {
  const { t } = useTranslation("programs");
  const input = useRef<HTMLInputElement>(null);

  function add(picked: File[]) {
    const names = new Set(picked.map((file) => file.name));
    onChange([...files.filter((file) => !names.has(file.name)), ...picked]);
  }

  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{t("upload_files")}</Label>
      <input
        ref={input}
        type="file"
        multiple
        hidden
        aria-label={t("upload_files")}
        onChange={(e) => {
          add([...(e.target.files ?? [])]);
          e.target.value = "";
        }}
      />
      {files.length > 0 && (
        <ul className="divide-y divide-border rounded-lg border border-border text-xs">
          {files.map((file) => (
            <li key={file.name} className="flex items-center gap-2 px-3 py-1.5">
              <FileIcon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <span className="min-w-0 flex-1 truncate font-mono">{file.name}</span>
              <span className="shrink-0 text-muted-foreground">{formatBytes(file.size)}</span>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={t("upload_remove", { name: file.name })}
                onClick={() => onChange(files.filter((other) => other !== file))}
              >
                <X className="h-3.5 w-3.5" />
              </Button>
            </li>
          ))}
        </ul>
      )}
      <div>
        <Button id={id} type="button" size="sm" variant="outline" onClick={() => input.current?.click()}>
          <Upload className="h-4 w-4" />
          {t("upload_choose")}
        </Button>
      </div>
      <p className="text-xs leading-relaxed text-muted-foreground">{t("upload_hint")}</p>
    </div>
  );
}
