import { useEffect, useId, useRef, useState } from "react";
import { api, humanizeError } from "@/lib/api";
import type { ServerExtraPort, ServerStartupSettings } from "@/lib/types";
import { extraPortsValid, STARTUP_KEYS, type ExtraPortDraft } from "./config.utils";

function portDraftOf(portsKey: string): ExtraPortDraft[] {
  return (JSON.parse(portsKey) as ServerExtraPort[]).map(({ protocol, port }) => ({ protocol, port: String(port) }));
}

export function useStartupDraft(serverName: string, currentExtraPorts?: ServerExtraPort[]) {
  const portsId = useId();
  const portsKey = JSON.stringify((currentExtraPorts ?? []).map(({ protocol, port }) => ({ protocol, port })));
  const [ports, setPorts] = useState<{ name: string; original: string; draft: ExtraPortDraft[] } | null>(null);
  const startupId = useId();
  const [startupOpen, setStartupOpen] = useState(false);
  const [startup, setStartup] = useState<{
    name: string;
    original: ServerStartupSettings;
    draft: ServerStartupSettings;
  } | null>(null);
  const [startupLoading, setStartupLoading] = useState(false);
  const [startupError, setStartupError] = useState<string | null>(null);
  const startupGeneration = useRef(0);
  const startupBusy = useRef(false);

  useEffect(() => {
    startupGeneration.current += 1;
    startupBusy.current = false;
    setStartupOpen(false);
    setStartup(null);
    setStartupError(null);
    setStartupLoading(false);
    setPorts(null);
    return () => {
      startupGeneration.current += 1;
    };
  }, [serverName]);

  useEffect(() => {
    setPorts((previous) =>
      previous?.name === serverName
        ? previous
        : { name: serverName, original: portsKey, draft: portDraftOf(portsKey) },
    );
  }, [serverName, portsKey]);

  const currentPorts = ports?.name === serverName ? ports : null;
  const extraPorts = (currentPorts?.draft ?? []).map(({ protocol, port }) => ({ protocol, port: Number(port) }));
  const extraPortsChanged = currentPorts !== null && JSON.stringify(extraPorts) !== currentPorts.original;
  const extraPortsOk = extraPortsValid(extraPorts);

  function setPortDraft(draft: ExtraPortDraft[]) {
    setPorts((previous) => (previous?.name === serverName ? { ...previous, draft } : previous));
  }

  const currentStartup = startup?.name === serverName ? startup : null;
  const startupChanges: Partial<ServerStartupSettings> = currentStartup
    ? Object.fromEntries(
        STARTUP_KEYS.filter(
          (key) => JSON.stringify(currentStartup.draft[key]) !== JSON.stringify(currentStartup.original[key]),
        ).map((key) => [key, currentStartup.draft[key]]),
      )
    : {};
  const launchChanged = ["java_flags", "args", "env"].some((key) => key in startupChanges);

  async function loadStartup() {
    if (startupBusy.current) return;
    startupBusy.current = true;
    const ticket = ++startupGeneration.current;
    setStartupLoading(true);
    setStartupError(null);
    try {
      const value = await api.getStartupSettings(serverName);
      if (ticket === startupGeneration.current) setStartup({ name: serverName, original: value, draft: value });
    } catch (reason) {
      if (ticket === startupGeneration.current) setStartupError(humanizeError(reason));
    } finally {
      if (ticket === startupGeneration.current) {
        startupBusy.current = false;
        setStartupLoading(false);
      }
    }
  }

  function setStartupField<K extends keyof ServerStartupSettings>(key: K, value: ServerStartupSettings[K]) {
    setStartup((previous) =>
      previous?.name === serverName ? { ...previous, draft: { ...previous.draft, [key]: value } } : previous,
    );
  }

  function discardDrafts() {
    setPorts((previous) => previous && { ...previous, draft: portDraftOf(previous.original) });
    setStartup((previous) => previous && { ...previous, draft: previous.original });
  }

  function commitDrafts() {
    setPorts((previous) => previous && { ...previous, original: JSON.stringify(extraPorts) });
    setStartup((previous) => previous && { ...previous, original: previous.draft });
  }

  return {
    portsId,
    currentPorts,
    extraPorts,
    extraPortsChanged,
    extraPortsOk,
    setPortDraft,
    startupId,
    startupOpen,
    setStartupOpen,
    currentStartup,
    startupLoading,
    startupError,
    startupChanges,
    launchChanged,
    loadStartup,
    setStartupField,
    discardDrafts,
    commitDrafts,
  };
}
