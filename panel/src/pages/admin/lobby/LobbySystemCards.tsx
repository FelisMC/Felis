import { useEffect, useState } from "react";
import { AlertTriangle, Loader2, Wrench } from "lucide-react";
import { useTranslation } from "react-i18next";
import { HostTaskNotice, HostTaskStatus, useHostSupport, useHostTask } from "@/components/HostTask";
import { MessageLine } from "@/components/MessageLine";
import { FeedbackLine } from "@/components/players/shared";
import { rconReply, type Feedback } from "@/components/players/accessLists.utils";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, humanizeError } from "@/lib/api";
import { MC_NAME } from "@/lib/naming";
import { useTier } from "@/lib/tier";

export function BuilderAccess({ ready }: { ready: boolean }) {
  const { t } = useTranslation("lobby");
  const [player, setPlayer] = useState("");
  const [busy, setBusy] = useState(false);
  const [fb, setFb] = useState<Feedback>(null);

  async function grant(value: boolean) {
    const name = player.trim();
    setBusy(true);
    setFb(null);
    try {
      const result = await api.accessPermission("lobby", "set", name, "felis.lobby.build", value);
      if (result.result === "unknown") {
        setFb({ kind: "warn", ...rconReply(result.output, t("builder_unconfirmed")) });
        return;
      }
      setFb({ kind: "ok", ...rconReply(result.output, t(value ? "builder_granted" : "builder_revoked", { player: name })) });
    } catch (error) {
      setFb({ kind: "err", msg: humanizeError(error) });
    } finally {
      setBusy(false);
    }
  }

  const invalidPlayer = !MC_NAME.test(player.trim());
  return (
    <Card className="overflow-hidden">
      <CardHeader>
        <CardTitle>{t("builder_title")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-3 pt-4">
        <p className="text-sm text-muted-foreground">{t("builder_hint")}</p>
        <Label htmlFor="builder-player">{t("builder_player")}</Label>
        <Input id="builder-player" value={player} onChange={(e) => setPlayer(e.target.value)} placeholder="Steve" />
        <div className="flex flex-wrap gap-2">
          <Button disabled={!ready || busy || invalidPlayer} onClick={() => void grant(true)}>
            {t("builder_grant")}
          </Button>
          <Button variant="outline" disabled={!ready || busy || invalidPlayer} onClick={() => void grant(false)}>
            {t("builder_revoke")}
          </Button>
        </div>
        {!ready && <p className="text-sm text-muted-foreground">{t("builder_running")}</p>}
        <FeedbackLine fb={fb} />
      </CardContent>
    </Card>
  );
}

/** MissingSpace renders setup/converge guidance when login or lobby server is absent. */
export function MissingSpace({ name, onCreated }: { name: "login" | "lobby"; onCreated: () => void }) {
  const { t } = useTranslation("lobby");
  const { isOwner } = useTier();
  return (
    <Card>
      <CardContent className="space-y-4">
        <div className="flex gap-3">
          <AlertTriangle className="mt-0.5 h-5 w-5 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
          <div className="space-y-1">
            <h2 className="text-sm font-semibold">{t(`${name}_missing_title`)}</h2>
            <p className="max-w-3xl text-sm leading-relaxed text-muted-foreground">
              {isOwner ? <OwnerMissingHint /> : t("missing_hint_admin")}
            </p>
          </div>
        </div>
        {isOwner && <CreateSystemServers onCreated={onCreated} />}
      </CardContent>
    </Card>
  );
}

function OwnerMissingHint() {
  const { t } = useTranslation("lobby");
  const supports = useHostSupport();
  return t(supports("converge") ? "missing_hint_owner" : "missing_hint_cluster");
}

function CreateSystemServers({ onCreated }: { onCreated: () => void }) {
  const { t } = useTranslation("lobby");
  const host = useHostTask(["converge"]);
  const done = host.task?.state === "succeeded" ? host.task.id : null;
  useEffect(() => {
    if (done) onCreated();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- Reload once per succeeded task id; onCreated identity may change.
  }, [done]);
  if (host.unsupported) return null;

  return (
    <div className="space-y-3 pl-8">
      <HostTaskNotice otherRunning={host.otherRunning} available={host.available} loading={host.loading} listError={host.listError} />
      <Button
        disabled={!host.available || host.busy}
        onClick={() => void host.start({ action: "converge", params: { userRcon: "false" }, confirmMaintenance: false })}
      >
        {host.starting || host.running ? <Loader2 className="animate-spin" /> : <Wrench />}
        {t("missing_create")}
      </Button>
      {host.error && <MessageLine kind="error" message={host.error} />}
      {host.task && <HostTaskStatus task={host.task} />}
    </div>
  );
}
