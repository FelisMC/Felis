import { sameValue } from "@/components/server-config/config.utils";
import type { Experience } from "@/lib/experience";

/** rebaseExperience applies the settings edited since base to the latest file and keeps everything else in it. */
export function rebaseExperience(edited: Experience, base: Experience, latest: Experience): Experience {
  const changed = Object.entries(edited).filter(([key, value]) => !sameValue(value, base[key]));
  return { ...latest, ...Object.fromEntries(changed) };
}
