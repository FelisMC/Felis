import { useTranslation } from "react-i18next";
import { CustomJarField } from "@/components/CustomJarField";
import { StartupArgumentList } from "@/components/server-config/SettingsLayout";
import { RUNTIMES, type Runtime } from "@/components/software.utils";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { MAX_COMMAND_PARTS, type RunChoice } from "./program.utils";

interface ProgramRunFieldsProps {
  idPrefix: string;
  kind: "jar" | "image";
  choice: RunChoice;
  onChange: (change: Partial<RunChoice>) => void;
  jarFile: File | null;
  onJarFile: (file: File | null) => void;
  /** The existing program whose files are listed for a jar already there. */
  server?: string;
  disabled?: boolean;
}

/** ProgramRunFields picks the jar and its Java version, or the image and its command. */
export function ProgramRunFields({ idPrefix, kind, choice, onChange, jarFile, onJarFile, server, disabled = false }: ProgramRunFieldsProps) {
  const { t } = useTranslation(["servers", "programs"]);

  if (kind === "image") {
    return (
      <>
        <div className="grid gap-2">
          <Label htmlFor={`${idPrefix}-image`}>{t("programs:image")}</Label>
          <Input
            id={`${idPrefix}-image`}
            className="font-mono"
            placeholder="docker.io/library/nginx:1.29"
            autoComplete="off"
            spellCheck={false}
            value={choice.image}
            disabled={disabled}
            onChange={(e) => onChange({ image: e.target.value })}
            aria-describedby={`${idPrefix}-image-hint`}
          />
          <p id={`${idPrefix}-image-hint`} className="text-xs leading-relaxed text-muted-foreground">{t("programs:image_hint")}</p>
        </div>
        <StartupArgumentList
          label={t("programs:command")}
          hint={t("programs:command_hint")}
          values={choice.command}
          max={MAX_COMMAND_PARTS}
          onChange={(command) => onChange({ command })}
        />
      </>
    );
  }

  return (
    <>
      <div className="grid gap-2">
        <Label htmlFor={`${idPrefix}-java`}>{t("software_java")}</Label>
        <Select value={String(choice.java)} disabled={disabled} onValueChange={(v) => onChange({ java: Number(v) as Runtime })}>
          <SelectTrigger id={`${idPrefix}-java`} aria-describedby={`${idPrefix}-java-hint`}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {RUNTIMES.map((version) => (
              <SelectItem key={version} value={String(version)}>{t("software_java_option", { version })}</SelectItem>
            ))}
          </SelectContent>
        </Select>
        <p id={`${idPrefix}-java-hint`} className="text-xs text-muted-foreground">{t("software_java_custom_hint")}</p>
      </div>
      <CustomJarField
        idPrefix={idPrefix}
        path={choice.jar}
        onPath={(jar) => onChange({ jar })}
        file={jarFile}
        onFile={onJarFile}
        server={server}
        disabled={disabled}
      />
    </>
  );
}
