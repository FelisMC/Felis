import { Snowflake, Square } from "lucide-react";
import { useTranslation } from "react-i18next";
import { startFailure } from "@/components/phase.utils";
import { PowerButton } from "@/components/PowerButton";
import { Card, CardContent } from "@/components/ui/card";
import { DesiredState } from "@/lib/domain";
import type { ServerStatus } from "@/lib/types";

function reasonKey(status: ServerStatus): string {
  if (status.desiredState === DesiredState.Hibernated) return "hibernated_files";
  return startFailure(status) === null ? "stopped_required" : "start_failed_files";
}

/** FilesUnavailable says why the files of a server cannot be reached and offers the power action that helps. */
export function FilesUnavailable({ name, status, onChanged }: { name: string; status: ServerStatus; onChanged: () => void }) {
  const { t } = useTranslation("files");
  const hibernated = status.desiredState === DesiredState.Hibernated;
  const Icon = hibernated ? Snowflake : Square;
  const reason = reasonKey(status);
  return (
    <Card>
      <CardContent className="flex flex-col items-center gap-3 py-14 text-center">
        <Icon className="h-7 w-7 text-muted-foreground/70" />
        <div>
          <p className="font-medium">{t(`${reason}_title`)}</p>
          <p className="mx-auto mt-1 max-w-md text-sm text-muted-foreground">{t(`${reason}_body`)}</p>
        </div>
        <PowerButton
          name={name}
          phase={status.phase}
          desiredState={status.desiredState}
          failed={startFailure(status) !== null}
          playersOnline={status.playersOnline}
          playerCountUnknown={status.playerCountUnknown}
          retiring={status.retiring}
          diskFull={status.diskFull}
          disk={status.disk}
          stopOnly={!hibernated}
          onChanged={onChanged}
          className="items-center"
        />
      </CardContent>
    </Card>
  );
}
