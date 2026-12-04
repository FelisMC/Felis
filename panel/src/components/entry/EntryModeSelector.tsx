import { ArrowRight, DoorOpen, Globe, LogIn, Server, ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { EntryModes } from "@/lib/domain";
import type { EntryPolicySettings } from "@/lib/types";
import { modeChangePatch, nextRadioIndex, previewTargetLabel } from "./playerEntry.utils";

const MODES = [
  { value: EntryModes.Lobby, icon: DoorOpen },
  { value: EntryModes.Direct, icon: Server },
  { value: EntryModes.Domain, icon: Globe },
] as const;

// Solid card-mixed surfaces so the preview pointer hides the strip top border cleanly.
const CALLOUT_FILL = "bg-[color:color-mix(in_srgb,hsl(var(--primary))_5%,hsl(var(--card)))]";
const CALLOUT_EDGE = "border-[color:color-mix(in_srgb,hsl(var(--primary))_40%,hsl(var(--card)))]";

interface EntryModeSelectorProps {
  draft: EntryPolicySettings;
  effectiveNoLobby: boolean;
  busy: boolean;
  onModeChange: (patch: Partial<EntryPolicySettings>) => void;
}

export function EntryModeSelector({
  draft,
  effectiveNoLobby,
  busy,
  onModeChange,
}: EntryModeSelectorProps) {
  const { t } = useTranslation("admin");
  const choices = effectiveNoLobby ? MODES.filter(({ value }) => value !== EntryModes.Lobby) : MODES;
  const modeIndex = choices.findIndex(({ value }) => value === draft.mode);

  return (
    <div className="space-y-3">
      <div
        role="radiogroup"
        aria-label={t("entry_mode")}
        className={`grid gap-3 ${effectiveNoLobby ? "sm:grid-cols-2" : "sm:grid-cols-3"}`}
        onKeyDown={(event) => {
          if (busy) return;
          const radios = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="radio"]'));
          const next = nextRadioIndex(event.key, radios.indexOf(event.target as HTMLButtonElement), radios.length);
          if (next === null) return;
          event.preventDefault();
          radios[next].focus();
          radios[next].click();
        }}
      >
        {choices.map(({ value: mode, icon: Icon }) => {
          const selected = draft.mode === mode;
          return (
            <Button
              key={mode}
              type="button"
              role="radio"
              tabIndex={selected ? 0 : -1}
              aria-checked={selected}
              variant="outline"
              disabled={busy}
              className={[
                "h-auto justify-start whitespace-normal px-4 py-3 text-left active:scale-100",
                selected ? "border-primary/40 bg-primary/5 ring-1 ring-primary/20" : "",
              ].filter(Boolean).join(" ")}
              onClick={() => {
                if (selected) return;
                onModeChange(modeChangePatch(mode));
              }}
            >
              <span className="space-y-1">
                <span className="flex items-center gap-2">
                  <Icon className={selected ? "text-primary" : "text-muted-foreground"} aria-hidden="true" />
                  {t(`entry_${mode}`)}
                </span>
                <span className="block text-xs font-normal leading-relaxed text-muted-foreground">
                  {t(`entry_${mode}_hint`)}
                </span>
              </span>
            </Button>
          );
        })}
      </div>
      <div
        className={`relative flex flex-wrap items-center gap-2 rounded-lg border px-4 py-3 text-sm ${CALLOUT_FILL} ${CALLOUT_EDGE}`}
        aria-label={t("entry_preview")}
      >
        {modeIndex >= 0 && (
          <span
            data-testid="entry-preview-tail"
            aria-hidden="true"
            className={[
              "absolute -top-[7px] hidden h-3.5 w-3.5 -translate-x-1/2 rotate-45 border-l border-t",
              "transition-[left] duration-200 ease-out motion-reduce:transition-none sm:block",
              CALLOUT_FILL,
              CALLOUT_EDGE,
            ].join(" ")}
            style={{
              left: `calc((100% + 0.75rem) * ${modeIndex} / ${choices.length} + (100% - ${(choices.length - 1) * 0.75}rem) / ${choices.length * 2})`,
            }}
          />
        )}
        <span className="flex items-center gap-2">
          <ShieldCheck className="h-4 w-4 text-primary" aria-hidden="true" />
          {t("entry_identity")}
        </span>
        {draft.requireAccountLink && (
          <>
            <ArrowRight className="h-4 w-4 text-muted-foreground" />
            <span className="flex items-center gap-2">
              <LogIn className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
              {t("entry_web")}
            </span>
          </>
        )}
        <ArrowRight className="h-4 w-4 text-muted-foreground" />
        <span className="font-medium">{previewTargetLabel(draft, t)}</span>
      </div>
    </div>
  );
}
