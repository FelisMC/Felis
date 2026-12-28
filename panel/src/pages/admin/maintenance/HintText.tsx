import type { DoctorFinding } from "@/lib/types";
import { findingHint } from "./findingHint";

const DOCS_ADDRESS = /(https:\/\/docs\.felismc\.com\/[\w/#-]+)/;

/** HintText shows what to do about a finding, with its documentation address as a link. */
export function HintText({ finding, zh }: { finding: Pick<DoctorFinding, "hint" | "hint_zh">; zh: boolean }) {
  const hint = findingHint(finding, zh);
  if (!hint) return null;
  return (
    <p className="text-xs leading-relaxed text-muted-foreground wrap-break-word">
      {hint.split(DOCS_ADDRESS).map((part, i) =>
        DOCS_ADDRESS.test(part) ? (
          <a key={i} href={part} target="_blank" rel="noopener noreferrer" className="text-primary hover:underline">
            {part}
          </a>
        ) : (
          part
        ),
      )}
    </p>
  );
}
