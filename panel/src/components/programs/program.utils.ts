import { splitImageRef } from "@/lib/format";
import type { CreateProgramRequest, ProgramMount, ProgramSpec } from "@/lib/types";

/** The memory a program needs at least, in GiB; mirrors minProgramMemory in internal/api/programs.go. */
export const MIN_PROGRAM_MEMORY_GIB = 64 / 1024;

/** Mirror the limits in internal/apis/felis/v1alpha1/program.go. */
const MAX_COMMAND_BYTES = 8192;
export const MAX_MOUNTS = 16;

/** Mirrors maxStartupArgs in internal/api/startup_settings.go. */
export const MAX_ARGS = 128;

/** RunChoice is what a program runs, as edited. */
export interface RunChoice {
  image: string;
  /** Empty runs the image's own command, with args. */
  commandLine: string;
  args: string[];
  /** Empty is root. */
  runAs: string;
  mounts: ProgramMount[];
  openToServers: boolean;
}

export const EMPTY_RUN: RunChoice = { image: "", commandLine: "", args: [], runAs: "", mounts: [], openToServers: false };

export function runChoiceOf(program: ProgramSpec, image: string, args: string[]): RunChoice {
  return {
    image: splitImageRef(image).tag,
    commandLine: program.commandLine ?? "",
    args,
    runAs: program.runAs ?? "",
    mounts: program.mounts ?? [],
    openToServers: !!program.openToServers,
  };
}

/** runRequest leaves out the arguments that a command line replaces. */
export function runRequest(run: RunChoice): Required<ProgramSpec & Pick<CreateProgramRequest, "image" | "args">> {
  const commandLine = run.commandLine.trim();
  return {
    image: run.image.trim(),
    commandLine,
    args: commandLine ? [] : run.args,
    runAs: run.runAs.trim(),
    mounts: run.mounts.map(({ path, source }) => ({ path: path.trim(), source: source.trim() })),
    openToServers: run.openToServers,
  };
}

function namesPlace(path: string): boolean {
  return !/[:\\]/.test(path) && path.split("/").every((part) => part !== "" && part !== "." && part !== "..");
}

export function mountValid({ path, source }: ProgramMount): boolean {
  const target = path.trim();
  return target.startsWith("/") && target !== "/data" && namesPlace(target.slice(1)) && namesPlace(source.trim());
}

export type RunIssue = "image" | "command" | "run_as" | "mounts";

/** runIssue names the first thing wrong with a choice. */
export function runIssue(run: RunChoice): RunIssue | null {
  if (!run.image.trim()) return "image";
  if (new TextEncoder().encode(run.commandLine.trim()).length > MAX_COMMAND_BYTES) return "command";
  if (!/^(\d{1,9}(:\d{1,9})?)?$/.test(run.runAs.trim())) return "run_as";
  const paths = new Set(run.mounts.map(({ path }) => path.trim()));
  if (paths.size < run.mounts.length || !run.mounts.every(mountValid)) return "mounts";
  return null;
}

/** programSummary says what a program runs in one line. */
export function programSummary(program: ProgramSpec, image = ""): string {
  const name = splitImageRef(image).tag.replace(/^docker\.io\/(library\/)?/, "");
  const [command] = (program.commandLine ?? "").split("\n");
  return command ? `${name} · ${command}` : name;
}

/** runsFrpClient tells the programs whose tunnels the panel edits, by their image and command. */
export function runsFrpClient(image: string, commandLine = ""): boolean {
  return /\bfrpc\b/.test(`${image} ${commandLine}`);
}
