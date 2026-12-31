import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { frpHostValid, parsePort } from "./frp.utils";

interface FrpServerFieldsProps {
  idPrefix: string;
  serverAddr: string;
  serverPort: string;
  disabled?: boolean;
  onAddrChange: (next: string) => void;
  onPortChange: (next: string) => void;
}

export function FrpServerFields({ idPrefix, serverAddr, serverPort, disabled, onAddrChange, onPortChange }: FrpServerFieldsProps) {
  const { t } = useTranslation("programs");
  const addrInvalid = serverAddr !== "" && !frpHostValid(serverAddr.trim());
  const portInvalid = parsePort(serverPort) === null;
  return (
    <div className="grid gap-4 sm:grid-cols-[minmax(0,1fr)_8rem]">
      <div className="grid content-start gap-2">
        <Label htmlFor={`${idPrefix}-addr`}>{t("frp_addr")}</Label>
        <Input
          id={`${idPrefix}-addr`}
          placeholder="frp.example.com"
          autoComplete="off"
          spellCheck={false}
          value={serverAddr}
          disabled={disabled}
          onChange={(e) => onAddrChange(e.target.value)}
          aria-invalid={addrInvalid || undefined}
          aria-describedby={`${idPrefix}-addr-hint`}
        />
        <p id={`${idPrefix}-addr-hint`} className={addrInvalid ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>
          {t(addrInvalid ? "frp_addr_invalid" : "frp_addr_hint")}
        </p>
      </div>
      <div className="grid content-start gap-2">
        <Label htmlFor={`${idPrefix}-port`}>{t("frp_port")}</Label>
        <Input
          id={`${idPrefix}-port`}
          inputMode="numeric"
          autoComplete="off"
          value={serverPort}
          disabled={disabled}
          onChange={(e) => onPortChange(e.target.value)}
          aria-invalid={portInvalid || undefined}
          aria-describedby={portInvalid ? `${idPrefix}-port-hint` : undefined}
        />
        {portInvalid && <p id={`${idPrefix}-port-hint`} className="text-xs text-destructive">{t("port_invalid")}</p>}
      </div>
    </div>
  );
}
