import { useEffect, useState } from "react";
import { EMPTY_SOFTWARE, type SoftwareChoice } from "@/components/software.utils";
import type { ServerSoftware } from "@/lib/types";
import { choiceOf } from "./config.utils";

type SoftwareSource = "software" | "image";

interface SoftwareDraft {
  name: string;
  /** The server's own choice as JSON; empty for a server image. */
  own: string;
  source: SoftwareSource;
  changing: boolean;
  software: SoftwareChoice;
  softwareConfirmed: boolean;
  imageConfirmed: boolean;
  eula: boolean;
  jarFile: File | null;
}

const sourceOf = (own: string): SoftwareSource => (own ? "software" : "image");

function untouched(name: string, own: string): SoftwareDraft {
  return {
    name,
    own,
    source: sourceOf(own),
    changing: false,
    software: own ? (JSON.parse(own) as SoftwareChoice) : EMPTY_SOFTWARE,
    softwareConfirmed: false,
    imageConfirmed: false,
    eula: false,
    jarFile: null,
  };
}

/** useSoftwareDraft holds the picked software or image; a pick outlives a change of the server's own, which then needs confirming again. */
export function useSoftwareDraft(serverName: string, currentImage: string, currentSoftware?: ServerSoftware) {
  const own = currentSoftware ? JSON.stringify(choiceOf(currentSoftware)) : "";
  const [draft, setDraft] = useState(() => untouched(serverName, own));

  useEffect(() => {
    setDraft((previous) => {
      const picking = previous.changing || previous.source !== sourceOf(previous.own);
      if (previous.name !== serverName || !picking) return untouched(serverName, own);
      return { ...previous, own, changing: previous.source === "software", softwareConfirmed: false, imageConfirmed: false };
    });
  }, [serverName, own, currentImage]);

  const change = (next: Partial<SoftwareDraft>) => setDraft((previous) => ({ ...previous, ...next }));

  return {
    source: draft.source,
    setSource: (source: SoftwareSource) => change({ source }),
    changingSoftware: draft.changing,
    setChangingSoftware: (changing: boolean) => change({ changing }),
    software: draft.software,
    setSoftware: (software: SoftwareChoice) => change({ software }),
    softwareConfirmed: draft.softwareConfirmed,
    setSoftwareConfirmed: (softwareConfirmed: boolean) => change({ softwareConfirmed }),
    imageConfirmed: draft.imageConfirmed,
    setImageConfirmed: (imageConfirmed: boolean) => change({ imageConfirmed }),
    eula: draft.eula,
    setEula: (eula: boolean) => change({ eula }),
    jarFile: draft.jarFile,
    setJarFile: (jarFile: File | null) => change({ jarFile }),
    resetSoftware: () => setDraft((previous) => untouched(previous.name, previous.own)),
  };
}
