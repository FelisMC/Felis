import type { TFunction } from "i18next";
import { jarPathValid, type Runtime } from "@/components/software.utils";
import { splitImageRef } from "@/lib/format";
import type { ProgramKind, ProgramReach, ProgramSpec } from "@/lib/types";

/** The memory a program needs at least, in GiB; mirrors minProgramMemory in internal/api/programs.go. */
export const MIN_PROGRAM_MEMORY_GIB = 64 / 1024;

/** Mirrors maxProgramCommand and maxProgramArgument in internal/api/handlers_programs.go. */
export const MAX_COMMAND_PARTS = 64;
const MAX_COMMAND_PART_BYTES = 4096;

/** Mirrors the limits of ProgramReach in internal/apis/felis/v1alpha1/program.go. */
export const MAX_REACH_TARGETS = 16;

/** programKinds lists what the caller may create. */
export function programKinds(staff: boolean): ProgramKind[] {
  return staff ? ["frpc", "jar", "image"] : ["frpc", "jar"];
}

/** programSummary says what a program runs in one line. */
export function programSummary(t: TFunction, program: ProgramSpec, image = ""): string {
  const kind = t(`programs:kind_${program.kind}`);
  switch (program.kind) {
    case "frpc":
      return kind;
    case "jar":
      return `${kind} · ${program.jar}`;
    case "image":
      return `${kind} · ${splitImageRef(image).tag}`;
  }
}

/** RunChoice is what a jar or an image program runs, as edited. */
export interface RunChoice {
  java: Runtime;
  jar: string;
  image: string;
  /** Empty runs the image's own command. */
  command: string[];
}

function commandValid(command: readonly string[]): boolean {
  const encoder = new TextEncoder();
  return (
    command[0] !== "" &&
    command.length <= MAX_COMMAND_PARTS &&
    command.every((part) => encoder.encode(part).length <= MAX_COMMAND_PART_BYTES)
  );
}

/** runReady reports whether a choice names everything its kind needs. */
export function runReady(kind: "jar" | "image", choice: RunChoice): boolean {
  if (kind === "jar") return jarPathValid(choice.jar.trim());
  return choice.image.trim() !== "" && commandValid(choice.command);
}

/** reachTargets names everything a program may connect to besides the internet. */
export function reachTargets(t: TFunction, reach: ProgramReach | undefined): string[] {
  return [...(reach?.gameEntry ? [t("programs:reach_game_entry")] : []), ...(reach?.servers ?? []), ...(reach?.cidrs ?? [])];
}

const ADDRESS_RE = /^[0-9a-f:.]*[:.][0-9a-f:.]*$/i;

/** addressShape reports whether text looks like an IP address; the API decides whether it is a private one. */
export function addressShape(text: string): boolean {
  return ADDRESS_RE.test(text);
}

/** networkShape reports whether text looks like an IP address or a network in CIDR notation. */
export function networkShape(text: string): boolean {
  const [address, bits = "0", ...rest] = text.split("/");
  return addressShape(address) && /^\d{1,3}$/.test(bits) && rest.length === 0;
}
