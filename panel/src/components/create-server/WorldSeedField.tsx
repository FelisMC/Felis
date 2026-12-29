import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { WORLD_SEED_MAX } from "./createServer.utils";

interface WorldSeedFieldProps {
  value: string;
  onChange: (next: string) => void;
}

export function WorldSeedField({ value, onChange }: WorldSeedFieldProps) {
  const { t } = useTranslation("servers");
  return (
    <div className="grid gap-2">
      <Label htmlFor="create-server-seed">{t("create_server_seed")}</Label>
      <Input
        id="create-server-seed"
        value={value}
        maxLength={WORLD_SEED_MAX}
        autoComplete="off"
        spellCheck={false}
        placeholder={t("create_server_seed_placeholder")}
        aria-describedby="create-server-seed-hint"
        onChange={(e) => onChange(e.target.value)}
      />
      <p id="create-server-seed-hint" className="text-xs text-muted-foreground">
        {t("create_server_seed_hint")}
      </p>
    </div>
  );
}
