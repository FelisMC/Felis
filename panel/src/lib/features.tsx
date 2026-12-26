import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api, isTransient } from "./api";
import { resolvePlatformCapabilities, type PlatformCapabilities } from "./capabilities";
import { STATUS_POLL_FAST_MS, useConfig, usePolling, useReturnToTab } from "./hooks";
import { useTier } from "./tier";
import type { PlatformFeaturesSettings } from "./types";

export const CLOSED_FEATURES: PlatformFeaturesSettings = {
  mode: "team",
  useLobby: false,
  lobbyAvailable: false,
  customImages: false,
  allowSubmissions: false,
  requireAccountLink: false,
  revision: "",
};

export interface FeaturesState {
  features: PlatformFeaturesSettings;
  loaded: boolean;
  apply: (next: PlatformFeaturesSettings) => void;
  reload: () => Promise<void>;
}

const FeaturesContext = createContext<FeaturesState>({
  features: CLOSED_FEATURES,
  loaded: false,
  apply: () => {},
  reload: async () => {},
});

export function FeaturesProvider({ children }: { children: ReactNode }) {
  const { identity } = useTier();
  const config = useConfig();
  const [features, setFeatures] = useState<PlatformFeaturesSettings>(CLOSED_FEATURES);
  const [loaded, setLoaded] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const seq = useRef(0);

  // A failed read keeps the values read before and leaves loaded as it was.
  const reload = useCallback(async () => {
    const ticket = ++seq.current;
    setRetrying(false);
    if (!identity || config?.nano) {
      setFeatures(CLOSED_FEATURES);
      setLoaded(false);
      return;
    }
    try {
      const next = await api.getFeatures();
      if (ticket !== seq.current) return;
      setFeatures((current) => (JSON.stringify(current) === JSON.stringify(next) ? current : next));
      setLoaded(true);
    } catch (e) {
      if (ticket === seq.current) setRetrying(isTransient(e));
    }
  }, [identity, config?.nano]);

  useEffect(() => {
    void reload();
  }, [reload]);
  usePolling(() => void reload(), retrying ? STATUS_POLL_FAST_MS : null);
  useReturnToTab(() => void reload());

  const apply = useCallback((next: PlatformFeaturesSettings) => {
    seq.current += 1;
    setRetrying(false);
    setFeatures(next);
    setLoaded(true);
  }, []);

  return (
    <FeaturesContext.Provider value={{ features, loaded, apply, reload }}>
      {children}
    </FeaturesContext.Provider>
  );
}

export function useFeatures(): FeaturesState {
  return useContext(FeaturesContext);
}

export function useCapabilities(): PlatformCapabilities {
  const config = useConfig();
  const { features, loaded } = useFeatures();
  return useMemo(() => resolvePlatformCapabilities(config, features, loaded), [config, features, loaded]);
}
