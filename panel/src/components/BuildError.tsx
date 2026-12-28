import { useTranslation } from "react-i18next";
import { buildErrorCause } from "@/lib/buildError";

/** BuildError explains a failed build's known cause above the recorded message. */
export function BuildError({ error }: { error: string }) {
  const { t } = useTranslation("submissions");
  const cause = buildErrorCause(error);
  return (
    <div className="min-w-0 space-y-0.5">
      {cause && <p>{t(`build_cause_${cause}`)}</p>}
      <p className="break-all whitespace-pre-wrap font-mono text-[11px] font-normal">{error}</p>
    </div>
  );
}
