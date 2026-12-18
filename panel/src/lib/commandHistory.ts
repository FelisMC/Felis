export const HISTORY_PREFIX = "felis:cmd:history:";
export const commandHistoryKey = (userID: string, name: string) => `${HISTORY_PREFIX}${userID}:${name}`;

function dropHistory(store: Storage | null): void {
  if (!store) return;
  try {
    for (let i = store.length - 1; i >= 0; i--) {
      const key = store.key(i);
      if (key?.startsWith(HISTORY_PREFIX)) store.removeItem(key);
    }
  } catch {
    /* storage unavailable */
  }
}

const local = () => (typeof localStorage !== "undefined" ? localStorage : null);
const session = () => (typeof sessionStorage !== "undefined" ? sessionStorage : null);

// History in localStorage outlives the tab and the account, so none is kept there.
dropHistory(local());

export function loadCommandHistory(userID: string, name: string): string[] {
  if (!userID) return [];
  try {
    const parsed: unknown = JSON.parse(sessionStorage.getItem(commandHistoryKey(userID, name)) ?? "[]");
    return Array.isArray(parsed) ? parsed.filter((cmd): cmd is string => typeof cmd === "string") : [];
  } catch {
    return [];
  }
}

export function persistCommandHistory(userID: string, name: string, history: string[]): void {
  if (!userID) return;
  try {
    sessionStorage.setItem(commandHistoryKey(userID, name), JSON.stringify(history));
  } catch {
    /* storage full — silently drop */
  }
}

export function clearCommandHistory(): void {
  dropHistory(session());
  dropHistory(local());
}
