export const HISTORY_PREFIX = "felis:cmd:history:";
export const commandHistoryKey = (name: string) => `${HISTORY_PREFIX}${name}`;

export function loadCommandHistory(name: string): string[] {
  try {
    const raw = sessionStorage.getItem(commandHistoryKey(name));
    return raw ? JSON.parse(raw) : [];
  } catch {
    return [];
  }
}

export function persistCommandHistory(name: string, history: string[]): void {
  try {
    sessionStorage.setItem(commandHistoryKey(name), JSON.stringify(history));
  } catch {
    /* storage full — silently drop */
  }
}

export function clearCommandHistory(): void {
  for (const store of [
    typeof sessionStorage !== "undefined" ? sessionStorage : null,
    typeof localStorage !== "undefined" ? localStorage : null,
  ]) {
    if (!store) continue;
    try {
      for (let i = store.length - 1; i >= 0; i--) {
        const key = store.key(i);
        if (key?.startsWith(HISTORY_PREFIX)) store.removeItem(key);
      }
    } catch {
      /* storage unavailable */
    }
  }
}
