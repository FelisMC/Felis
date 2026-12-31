import { useTranslation } from "react-i18next";
import { PhaseBadge } from "@/components/PhaseBadge";
import { shownPhase, startFailure } from "@/components/phase.utils";
import { programSummary } from "@/components/programs/program.utils";
import { Card, CardContent } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cpuUsage, limitsInForce, memoryUsage } from "@/lib/resourceUsage";
import { useCapabilities } from "@/lib/features";
import { useTier } from "@/lib/tier";
import type { Program } from "@/lib/types";
import { ServerActions } from "@/pages/servers/ServerRowActions";
import { ProtectedChip, ServerName, TagChips } from "@/pages/servers/ServerRowCells";
import type { UnifiedServer } from "@/pages/servers/servers.utils";

interface RowProps {
  program: Program;
  showOwner: boolean;
  onChanged: () => void;
}

function asServer(program: Program): UnifiedServer {
  return { ...program, autostartPolicy: undefined };
}

function useProgramTexts(program: Program) {
  const { t } = useTranslation("programs");
  const limits = limitsInForce(program);
  return {
    summary: program.program && programSummary(t, program.program, program.image),
    owner: program.owner ?? t("owner_platform"),
    cpu: cpuUsage(t, program.cpuMilli, limits.cpu),
    memory: memoryUsage(program.memoryBytes, limits.memory),
  };
}

function Actions({ program, compact, onChanged }: { program: Program; compact?: boolean; onChanged: () => void }) {
  const { isAdmin, isOwner } = useTier();
  const { isTeamMode } = useCapabilities();
  return (
    <ServerActions
      server={asServer(program)}
      isAdmin={isAdmin}
      isOwner={isOwner}
      teamMode={isTeamMode}
      compact={compact}
      onChanged={onChanged}
    />
  );
}

function Name({ program }: { program: Program }) {
  const { isAdmin } = useTier();
  return (
    <div className="flex min-w-0 max-w-88 items-center gap-x-1.5">
      <ServerName server={asServer(program)} isAdmin={isAdmin} />
      <ProtectedChip active={program.protected} />
      <TagChips tags={program.tags} inline />
    </div>
  );
}

function Status({ program }: { program: Program }) {
  return <PhaseBadge phase={shownPhase(program)} failure={startFailure(program)} autoRestarts={program.autoRestarts} />;
}

function ProgramRow({ program, showOwner, onChanged }: RowProps) {
  const { summary, owner, cpu, memory } = useProgramTexts(program);
  return (
    <TableRow>
      <TableCell>
        <Name program={program} />
        <p className="mt-0.5 max-w-88 truncate text-[11px] text-muted-foreground" title={summary}>{summary}</p>
      </TableCell>
      <TableCell className="whitespace-nowrap"><Status program={program} /></TableCell>
      {showOwner && <TableCell className="max-w-52 truncate text-muted-foreground" title={owner}>{owner}</TableCell>}
      <TableCell className="whitespace-nowrap font-mono tabular-nums">
        <span className="block text-foreground/90">{cpu}</span>
        <span className="block text-[11px] text-muted-foreground/65">{memory}</span>
      </TableCell>
      <TableCell className="whitespace-nowrap"><Actions program={program} compact onChanged={onChanged} /></TableCell>
    </TableRow>
  );
}

function ProgramCard({ program, showOwner, onChanged }: RowProps) {
  const { t } = useTranslation("programs");
  const { summary, owner, cpu, memory } = useProgramTexts(program);
  return (
    <li className="flex min-w-0">
      <Card className="min-w-0 flex-1">
        <CardContent className="grid gap-3">
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0">
              <Name program={program} />
              <p className="mt-0.5 truncate text-xs text-muted-foreground">{summary}</p>
            </div>
            <Status program={program} />
          </div>
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-xs">
            {showOwner && (
              <>
                <dt className="text-muted-foreground">{t("col_owner")}</dt>
                <dd className="truncate">{owner}</dd>
              </>
            )}
            <dt className="text-muted-foreground">{t("col_usage")}</dt>
            <dd className="font-mono tabular-nums">{cpu} · {memory}</dd>
          </dl>
          <div className="border-t border-border/50 pt-3">
            <Actions program={program} onChanged={onChanged} />
          </div>
        </CardContent>
      </Card>
    </li>
  );
}

export function ProgramList({ programs, showOwner, onChanged }: {
  programs: Program[];
  showOwner: boolean;
  onChanged: () => void;
}) {
  const { t } = useTranslation("programs");
  return (
    <>
      <ul className="grid gap-3 md:grid-cols-2 lg:hidden">
        {programs.map((p) => <ProgramCard key={p.name} program={p} showOwner={showOwner} onChanged={onChanged} />)}
      </ul>
      <Card className="hidden overflow-hidden lg:block">
        <Table className="text-xs">
          <TableHeader>
            <tr className="whitespace-nowrap">
              <TableHead>{t("col_name")}</TableHead>
              <TableHead>{t("col_status")}</TableHead>
              {showOwner && <TableHead>{t("col_owner")}</TableHead>}
              <TableHead className="w-[1%]">{t("col_usage")}</TableHead>
              <TableHead className="w-[1%] text-right">{t("col_actions")}</TableHead>
            </tr>
          </TableHeader>
          <TableBody>
            {programs.map((p) => <ProgramRow key={p.name} program={p} showOwner={showOwner} onChanged={onChanged} />)}
          </TableBody>
        </Table>
      </Card>
    </>
  );
}
