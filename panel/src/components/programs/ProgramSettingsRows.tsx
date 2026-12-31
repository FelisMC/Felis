import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { SettingRow } from "@/components/server-config/SettingsLayout";
import { Button } from "@/components/ui/button";
import { splitImageRef } from "@/lib/format";
import type { ProgramSpec, ServerStatus } from "@/lib/types";
import { reachTargets } from "./program.utils";
import { ProgramReachDialog } from "./ProgramReachDialog";
import { ProgramRunDialog } from "./ProgramRunDialog";

interface RowProps {
  name: string;
  status: ServerStatus;
  program: ProgramSpec;
  staff: boolean;
  onUpdated: () => void;
}

function RunSummary({ program, image }: { program: ProgramSpec; image: string }) {
  const { t } = useTranslation("programs");
  if (program.kind === "jar") return t("run_jar", { jar: program.jar, java: program.java });
  const { tag, short } = splitImageRef(image);
  return (
    <>
      {tag}
      {short && <span className="ml-2 font-mono text-xs text-muted-foreground">{t("servers:edit_server_image_build", { id: short })}</span>}
      {!!program.command?.length && (
        <span className="mt-1 block font-mono text-xs text-muted-foreground">{program.command.join(" ")}</span>
      )}
    </>
  );
}

/** ProgramRunRow shows what a program runs; only administrators change an image. */
export function ProgramRunRow({ name, status, program, staff, onUpdated }: RowProps) {
  const { t } = useTranslation("programs");
  const { kind } = program;
  return (
    <SettingRow label={t(`kind_${kind}`)} hint={t(`run_hint_${kind}`)}>
      <div className="flex items-center justify-between gap-3 lg:justify-end">
        {kind !== "frpc" && (
          <span className="min-w-0 break-words text-sm">
            <RunSummary program={program} image={status.image ?? ""} />
          </span>
        )}
        {kind === "frpc" && (
          <Button asChild size="sm" variant="outline" className="shrink-0">
            <Link to={`/servers/${name}/tunnels`}>{t("run_edit_tunnels")}</Link>
          </Button>
        )}
        {(kind === "jar" || (kind === "image" && staff)) && (
          <ProgramRunDialog name={name} status={status} program={{ ...program, kind }} onUpdated={onUpdated} />
        )}
      </div>
    </SettingRow>
  );
}

/** ProgramReachRow lists what a program may connect to; the tunnels of an frp client decide it for everyone but administrators. */
export function ProgramReachRow({ name, program, staff, onUpdated }: Omit<RowProps, "status">) {
  const { t } = useTranslation("programs");
  const targets = reachTargets(t, program.reach);
  return (
    <SettingRow label={t("reach_title")} hint={t(program.kind === "frpc" ? "reach_hint_frpc" : "reach_hint")}>
      <div className="flex items-center justify-between gap-3 lg:justify-end">
        <span className="min-w-0 break-words text-sm">
          {[t("reach_internet"), ...targets].join(t("list_separator"))}
        </span>
        {(staff || program.kind !== "frpc") && (
          <ProgramReachDialog name={name} program={program} staff={staff} onUpdated={onUpdated} />
        )}
      </div>
    </SettingRow>
  );
}
