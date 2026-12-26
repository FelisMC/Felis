import type { DoctorFinding } from "@/lib/types";

/** A hint without a Chinese text holds only commands, so only its documentation link changes. */
export function findingHint(finding: Pick<DoctorFinding, "hint" | "hint_zh">, zh: boolean): string | undefined {
  if (!zh) return finding.hint;
  return finding.hint_zh || finding.hint?.replaceAll("https://docs.felismc.com/en/", "https://docs.felismc.com/");
}
