import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useLocation, useNavigate } from "react-router";
import type { Identity } from "./types";
import { ACCESS_REFUSED_EVENT, api, isTransient, SESSION_EXPIRED_EVENT } from "./api";
import { deriveAuth, isTeamModeBlocked, isUnauthorized, type AuthState } from "./auth";
import { confirmLeave, hasUnsavedChanges, STATUS_POLL_FAST_MS, useAsyncAction, usePolling } from "./hooks";

// Only 401 signs out, and missing or malformed identity flags grant no elevated role.

export interface TierState extends AuthState {
  /** The platform-level role above admin, computed by the server. */
  isOwner: boolean;
  /** Awaitable, so a caller can navigate after the context has settled. */
  refresh: () => Promise<void>;
  /** Re-reads /me with the app mounted; a 401 sets sessionEnded and signs out unless edits are unsaved, and any other failure changes nothing. */
  revalidate: () => Promise<void>;
  /** True once a signed-in session was found to have ended (expired or revoked); identity stays set while edits are unsaved. */
  sessionEnded: boolean;
}

// A tab returning to view re-checks /me at most this often.
const REVALIDATE_EVERY_MS = 60_000;
// A role refusal re-checks at most this often, so polling a refused route does not re-read /me every time.
const ACCESS_RECHECK_MS = 10_000;

const TierContext = createContext<TierState>({
  identity: null,
  loading: true,
  isAdmin: false,
  isOwner: false,
  unauthenticated: false,
  teamModeBlocked: false,
  identityError: null,
  refresh: async () => {},
  revalidate: async () => {},
  sessionEnded: false,
});

export function TierProvider({ children }: { children: ReactNode }) {
  const [identity, setIdentity] = useState<Identity | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);

  // Only the latest call commits its result, so a logout's late /me cannot undo a newer login.
  const seq = useRef(0);

  const [sessionEnded, setSessionEnded] = useState(false);
  const loadingRef = useRef(true);
  const identityRef = useRef<Identity | null>(null);
  const revalidating = useRef(false);
  const lastCheck = useRef(0);

  const refresh = useCallback(async () => {
    const ticket = ++seq.current;
    loadingRef.current = true;
    setLoading(true);
    try {
      const id = await api.me();
      if (ticket === seq.current) {
        identityRef.current = id;
        setIdentity(id);
        setError(null);
        setSessionEnded(false);
      }
    } catch (e) {
      // deriveAuth needs the error to tell a 401 from a transient failure.
      if (ticket === seq.current) {
        identityRef.current = null;
        setIdentity(null);
        setError(e);
      }
    } finally {
      if (ticket === seq.current) {
        loadingRef.current = false;
        setLoading(false);
      }
      lastCheck.current = Date.now();
    }
  }, []);

  const revalidate = useCallback(async () => {
    // A refresh in flight owns the loading flag, and bumping the ticket under it would leave the spinner up for good.
    if (loadingRef.current || revalidating.current) return;
    revalidating.current = true;
    const ticket = ++seq.current;
    try {
      const id = await api.me();
      if (ticket !== seq.current) return;
      if (identityRef.current && identityRef.current.user_id !== id.user_id) {
        // Another account signed in, so the open page must not keep the previous one's data.
        await refresh();
        return;
      }
      // An unchanged identity keeps its object so nothing re-renders.
      if (JSON.stringify(id) !== JSON.stringify(identityRef.current)) {
        identityRef.current = id;
        setIdentity(id);
      }
      setError(null);
      setSessionEnded(false);
    } catch (e) {
      const ended = isUnauthorized(e);
      if (ticket !== seq.current) return;
      if (!ended && !isTeamModeBlocked(e)) {
        if (identityRef.current === null) setError(e);
        return;
      }
      const wasSignedIn = identityRef.current !== null;
      if (ended && wasSignedIn) setSessionEnded(true);
      if (ended && wasSignedIn && hasUnsavedChanges()) return;
      identityRef.current = null;
      setIdentity(null);
      setError(e);
    } finally {
      revalidating.current = false;
      lastCheck.current = Date.now();
    }
  }, [refresh]);

  useEffect(() => {
    void refresh();
  }, [refresh]);
  usePolling(() => void revalidate(), identity === null && isTransient(error) ? STATUS_POLL_FAST_MS : null);

  useEffect(() => {
    const onExpired = () => void revalidate();
    const onReturn = () => {
      if (document.visibilityState !== "visible") return;
      if (Date.now() - lastCheck.current < REVALIDATE_EVERY_MS) return;
      void revalidate();
    };
    const onRefused = () => {
      if (Date.now() - lastCheck.current < ACCESS_RECHECK_MS) return;
      void revalidate();
    };
    window.addEventListener(SESSION_EXPIRED_EVENT, onExpired);
    window.addEventListener(ACCESS_REFUSED_EVENT, onRefused);
    window.addEventListener("focus", onReturn);
    document.addEventListener("visibilitychange", onReturn);
    return () => {
      window.removeEventListener(SESSION_EXPIRED_EVENT, onExpired);
      window.removeEventListener(ACCESS_REFUSED_EVENT, onRefused);
      window.removeEventListener("focus", onReturn);
      document.removeEventListener("visibilitychange", onReturn);
    };
  }, [revalidate]);

  const state = deriveAuth(identity, error, loading);
  // Owner and admin flags fail closed independently.
  const isOwner = identity?.is_owner === true;

  return (
    <TierContext.Provider value={{ ...state, isOwner, refresh, revalidate, sessionEnded }}>
      {children}
    </TierContext.Provider>
  );
}

/** useTier reads the current identity/tier/auth state. */
export function useTier(): TierState {
  return useContext(TierContext);
}

/** useSignOut asks about unsaved changes, ends the session and re-reads the identity; a failed request keeps the session and reports why. */
export function useSignOut() {
  const { refresh } = useTier();
  const { run, busy, message } = useAsyncAction();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const signOut = async () => {
    if (!(await confirmLeave())) return;
    await run(async () => {
      await api.logout();
      // Signing in returns to this address, so the list drops this account's search from it.
      if (pathname === "/servers") await navigate(pathname, { replace: true });
      await refresh();
    });
  };
  return { signOut, signingOut: busy, error: message?.text ?? null };
}
