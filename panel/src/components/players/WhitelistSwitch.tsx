import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { SettingToggleRow } from "@/components/ui/form-field";
import { Switch } from "@/components/ui/switch";
import { api, humanizeError } from "@/lib/api";
import type { AccessListResult } from "@/lib/types";
import { switchFeedback, whitelistHintKey, type Feedback } from "./accessLists.utils";
import { FeedbackLine } from "./shared";

export function WhitelistSwitch({ server, list, onSwitched }: { server: string; list: AccessListResult; onSwitched: () => void }) {
  const { t } = useTranslation("servers");
  const [chosen, setChosen] = useState<{ list: AccessListResult; enabled: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [fb, setFb] = useState<Feedback>(null);
  const enabled = chosen?.list === list ? chosen.enabled : list.enabled;

  async function switchTo(next: boolean) {
    setBusy(true);
    setFb(null);
    setChosen({ list, enabled: next });
    try {
      setFb(switchFeedback(await api.accessWhitelistSwitch(server, next), t));
      onSwitched();
    } catch (e) {
      setChosen(null);
      throw e;
    } finally {
      setBusy(false);
    }
  }

  function toggle(next: boolean) {
    if (next && list.players.length === 0) {
      setConfirming(true);
      return;
    }
    switchTo(next).catch((e) => setFb({ kind: "err", msg: humanizeError(e) }));
  }

  return (
    <div className="space-y-2 rounded-md border border-border bg-muted/20 px-3 py-2">
      <SettingToggleRow
        id="whitelist-switch"
        label={t("access_whitelist_switch")}
        hint={t(whitelistHintKey(enabled))}
        control={<Switch id="whitelist-switch" checked={enabled === true} disabled={busy} onCheckedChange={toggle} />}
      />
      <FeedbackLine fb={fb} />
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t("access_whitelist_turn_on")}
        description={t("access_whitelist_turn_on_empty")}
        confirmLabel={t("access_whitelist_turn_on")}
        confirmVariant="default"
        onConfirm={() => switchTo(true)}
      />
    </div>
  );
}
