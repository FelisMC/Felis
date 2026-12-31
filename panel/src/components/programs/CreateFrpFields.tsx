import { useTranslation } from "react-i18next";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { FrpServerForm } from "./createProgram.utils";
import { MAX_FRP_TOKEN, parsePort } from "./frp.utils";
import { FrpServerFields } from "./FrpServerFields";

interface CreateFrpFieldsProps {
  frp: FrpServerForm;
  /** Administrators may lead a tunnel to the game entry. */
  canPublishGame: boolean;
  onChange: (change: Partial<FrpServerForm>) => void;
}

export function CreateFrpFields({ frp, canPublishGame, onChange }: CreateFrpFieldsProps) {
  const { t } = useTranslation("programs");
  const portInvalid = parsePort(frp.gamePort) === null;
  return (
    <>
      <FrpServerFields
        idPrefix="cp-frp"
        serverAddr={frp.serverAddr}
        serverPort={frp.serverPort}
        onAddrChange={(serverAddr) => onChange({ serverAddr })}
        onPortChange={(serverPort) => onChange({ serverPort })}
      />
      <div className="grid gap-2">
        <Label htmlFor="cp-frp-token">{t("frp_token")}</Label>
        <Input
          id="cp-frp-token"
          type="password"
          autoComplete="new-password"
          maxLength={MAX_FRP_TOKEN}
          value={frp.token}
          onChange={(e) => onChange({ token: e.target.value })}
          aria-describedby="cp-frp-token-hint"
        />
        <p id="cp-frp-token-hint" className="text-xs text-muted-foreground">{t("frp_token_hint")}</p>
      </div>
      {canPublishGame && (
        <div className="grid gap-3 rounded-lg border border-border p-3">
          <label className="flex cursor-pointer items-start gap-2 text-sm">
            <Checkbox className="mt-0.5" checked={frp.publishGame} onChange={(e) => onChange({ publishGame: e.target.checked })} />
            <span>
              {t("frp_publish_game")}
              <span className="block text-xs leading-relaxed text-muted-foreground">{t("frp_publish_game_hint")}</span>
            </span>
          </label>
          {frp.publishGame && (
            <div className="grid gap-2 pl-6">
              <Label htmlFor="cp-frp-game-port">{t("tunnel_remote_port")}</Label>
              <Input
                id="cp-frp-game-port"
                className="max-w-32"
                inputMode="numeric"
                autoComplete="off"
                value={frp.gamePort}
                onChange={(e) => onChange({ gamePort: e.target.value })}
                aria-invalid={portInvalid || undefined}
                aria-describedby="cp-frp-game-port-hint"
              />
              <p id="cp-frp-game-port-hint" className={portInvalid ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>
                {t(portInvalid ? "port_invalid" : "frp_game_port_hint")}
              </p>
            </div>
          )}
        </div>
      )}
    </>
  );
}
