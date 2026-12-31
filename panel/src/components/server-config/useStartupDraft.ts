import { useEffect, useId, useRef, useState } from "react";
import { api, humanizeError } from "@/lib/api";
import { rebase, sameValue } from "@/lib/rebase";
import type { ServerExtraPort, ServerExtraPortRequest, ServerSettingsBase, ServerStartupSettings } from "@/lib/types";
import { extraPortsValid, STARTUP_KEYS, type ExtraPortDraft } from "./config.utils";

function portDraftOf(portsKey: string): ExtraPortDraft[] {
  return (JSON.parse(portsKey) as ServerExtraPort[]).map(({ protocol, port }) => ({ protocol, port: String(port) }));
}

const portsOf = (draft: ExtraPortDraft[]) => draft.map(({ protocol, port }) => ({ protocol, port: Number(port) }));

/** An edited draft keeps the list it started from, so a save can tell whether somebody else changed it. */
interface PortsState {
  name: string;
  original: string;
  draft: ExtraPortDraft[];
}

interface StartupState {
  name: string;
  original: ServerStartupSettings;
  draft: ServerStartupSettings;
}

const portsEdited = ({ original, draft }: PortsState) => JSON.stringify(portsOf(draft)) !== original;

const editedStartupKeys = ({ original, draft }: StartupState) =>
  STARTUP_KEYS.filter((key) => !sameValue(draft[key], original[key]));

const pick = (settings: ServerStartupSettings, keys: readonly (keyof ServerStartupSettings)[]) =>
  Object.fromEntries(keys.map((key) => [key, settings[key]])) as Partial<ServerStartupSettings>;

export function useStartupDraft(serverName: string, isProgram: boolean, currentExtraPorts?: ServerExtraPort[]) {
  const portsId = useId();
  const portsKey = JSON.stringify((currentExtraPorts ?? []).map(({ protocol, port }) => ({ protocol, port })));
  const [ports, setPorts] = useState<PortsState | null>(null);
  const startupId = useId();
  const [startupOpen, setStartupOpen] = useState(false);
  const [startup, setStartup] = useState<StartupState | null>(null);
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
      previous?.name === serverName && portsEdited(previous)
        ? previous
        : { name: serverName, original: portsKey, draft: portDraftOf(portsKey) },
    );
  }, [serverName, portsKey]);

  const currentPorts = ports?.name === serverName ? ports : null;
  const extraPorts = portsOf(currentPorts?.draft ?? []);
  const extraPortsChanged = currentPorts !== null && portsEdited(currentPorts);
  const extraPortsOk = extraPortsValid(extraPorts, isProgram);

  function setPortDraft(draft: ExtraPortDraft[]) {
    setPorts((previous) => (previous?.name === serverName ? { ...previous, draft } : previous));
  }

  const currentStartup = startup?.name === serverName ? startup : null;
  const editedKeys = currentStartup ? editedStartupKeys(currentStartup) : [];
  const startupChanges = currentStartup ? pick(currentStartup.draft, editedKeys) : {};
  const settingsBase: ServerSettingsBase = {
    ...(currentStartup ? pick(currentStartup.original, editedKeys) : {}),
    ...(currentPorts && extraPortsChanged
      ? { extraPorts: JSON.parse(currentPorts.original) as ServerExtraPortRequest[] }
      : {}),
  };

  async function loadStartup() {
    if (startupBusy.current) return;
    startupBusy.current = true;
    const ticket = ++startupGeneration.current;
    setStartupLoading(true);
    setStartupError(null);
    try {
      const value = await api.getStartupSettings(serverName);
      if (ticket === startupGeneration.current) {
        setStartup((previous) =>
          previous && editedStartupKeys(previous).length > 0
            ? previous
            : { name: serverName, original: value, draft: value },
        );
      }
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

  function toggleStartup() {
    setStartupOpen(!startupOpen);
    if (!startupOpen && editedKeys.length === 0) void loadStartup();
  }

  function discardDrafts() {
    setPorts({ name: serverName, original: portsKey, draft: portDraftOf(portsKey) });
    setStartup((previous) => previous && { ...previous, draft: previous.original });
    if (currentStartup) void loadStartup();
  }

  function commitDrafts() {
    setPorts((previous) => previous && { ...previous, original: JSON.stringify(extraPorts) });
    setStartup((previous) => previous && { ...previous, original: previous.draft });
    if (currentStartup) void loadStartup();
  }

  /** rebaseDrafts makes the values stored now the ones the edits started from and keeps the edits. */
  function rebaseDrafts(latestPorts: ServerExtraPortRequest[], latestStartup: ServerStartupSettings | null) {
    const original = JSON.stringify(latestPorts);
    setPorts((previous) => {
      if (previous?.name !== serverName) return previous;
      return { ...previous, original, draft: portsEdited(previous) ? previous.draft : portDraftOf(original) };
    });
    setStartup((previous) => {
      if (previous?.name !== serverName || !latestStartup) return previous;
      return { ...previous, original: latestStartup, draft: rebase(previous.draft, previous.original, latestStartup) };
    });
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
    toggleStartup,
    currentStartup,
    startupLoading,
    startupError,
    startupChanges,
    settingsBase,
    loadStartup,
    setStartupField,
    discardDrafts,
    commitDrafts,
    rebaseDrafts,
  };
}
