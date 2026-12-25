import { useCallback, useEffect, useState } from "react";
import { EMPTY_SOFTWARE, type SoftwareChoice } from "@/components/software.utils";
import type { ServerSoftware } from "@/lib/types";
import { choiceOf } from "./config.utils";

/** useSoftwareDraft holds the picked software or image, and starts over when the server's own changes. */
export function useSoftwareDraft(serverName: string, currentImage: string, currentSoftware?: ServerSoftware) {
  const softwareKey = currentSoftware ? JSON.stringify(choiceOf(currentSoftware)) : "";
  const [source, setSource] = useState<"software" | "image">(currentSoftware ? "software" : "image");
  const [changingSoftware, setChangingSoftware] = useState(false);
  const [software, setSoftware] = useState<SoftwareChoice>(choiceOf(currentSoftware));
  const [softwareConfirmed, setSoftwareConfirmed] = useState(false);
  const [imageConfirmed, setImageConfirmed] = useState(false);
  const [eula, setEula] = useState(false);
  const [jarFile, setJarFile] = useState<File | null>(null);

  const resetSoftware = useCallback(() => {
    setSource(softwareKey ? "software" : "image");
    setChangingSoftware(false);
    setSoftware(softwareKey ? (JSON.parse(softwareKey) as SoftwareChoice) : EMPTY_SOFTWARE);
    setSoftwareConfirmed(false);
    setImageConfirmed(false);
    setEula(false);
    setJarFile(null);
  }, [softwareKey]);
  useEffect(() => resetSoftware(), [resetSoftware, serverName, currentImage]);

  return {
    source, setSource,
    changingSoftware, setChangingSoftware,
    software, setSoftware,
    softwareConfirmed, setSoftwareConfirmed,
    imageConfirmed, setImageConfirmed,
    eula, setEula,
    jarFile, setJarFile,
    resetSoftware,
  };
}
