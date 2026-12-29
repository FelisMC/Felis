import { useState } from "react";
import { Loader2, RotateCcw, Square } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { SystemSpace } from "@/lib/capabilities";
import { useConfirmArmed } from "@/lib/hooks";

interface Props {
  name: string;
  kind: "stop" | "restart";
  players: number;
  countUnknown: boolean;
  /** The confirmed action is being sent. */
  busy: boolean;
  blocked: boolean;
  size: "sm" | "default";
  onCancel: () => void;
  /** notice asks for a warning in the game 30 seconds before a restart; a stop always sends one. */
  onConfirm: (notice: boolean) => void;
}

const ACTION = {
  stop: { icon: <Square />, label: "stop", busyLabel: "stopping" },
  restart: { icon: <RotateCcw />, label: "restart", busyLabel: "restarting" },
};

function questionKey({ name, kind, players, countUnknown }: Pick<Props, "name" | "kind" | "players" | "countUnknown">): string {
  if (name === SystemSpace.Login) return `${kind}_confirm_login`;
  if (players > 0) return `${kind}_confirm_players`;
  return countUnknown ? `${kind}_confirm_unknown` : `${kind}_confirm_none`;
}

/** PowerConfirm asks before a stop or restart that may disconnect players. */
export function PowerConfirm({ name, kind, players, countUnknown, busy, blocked, size, onCancel, onConfirm }: Props) {
  const { t } = useTranslation("servers");
  const armed = useConfirmArmed(true);
  const [notice, setNotice] = useState(false);
  const action = ACTION[kind];
  return (
    <div role="alert" className="flex animate-pop-in flex-wrap items-center justify-end gap-2">
      <span className="text-xs font-medium text-foreground">
        {t(questionKey({ name, kind, players, countUnknown }), { count: players })}
      </span>
      {kind === "restart" && name !== SystemSpace.Login && (players > 0 || countUnknown) && (
        <label className="flex cursor-pointer items-center gap-1.5 text-xs text-foreground">
          <Checkbox checked={notice} disabled={busy} onChange={(e) => setNotice(e.target.checked)} />
          {t("restart_notice")}
        </label>
      )}
      <Button size={size} variant="outline" onClick={onCancel} disabled={busy}>
        {t("common:cancel")}
      </Button>
      <Button size={size} variant="destructive" onClick={() => onConfirm(notice)} disabled={busy || !armed || blocked}>
        {busy ? <Loader2 className="animate-spin" /> : action.icon}
        {t(busy ? action.busyLabel : action.label)}
      </Button>
    </div>
  );
}
