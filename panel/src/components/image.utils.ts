const TAG = /^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$/;

/** wildcardRepo returns the repository of a "repo:*" whitelist entry, or null for any other entry. */
export function wildcardRepo(entry: string): string | null {
  return entry.endsWith(":*") ? entry.slice(0, -2) : null;
}

/** entryOf finds the whitelist entry that admits an unpinned reference; an exact entry wins over a wildcard. */
export function entryOf(ref: string, entries: string[]): string | undefined {
  if (entries.includes(ref)) return ref;
  return entries.find((entry) => {
    const repo = wildcardRepo(entry);
    return repo !== null && ref.startsWith(`${repo}:`) && !ref.includes("@");
  });
}

/** imageReady rejects an empty reference and one whose tag is still missing or invalid. */
export function imageReady(ref: string): boolean {
  const name = ref.split("@")[0];
  const last = name.slice(name.lastIndexOf("/") + 1);
  const colon = last.indexOf(":");
  return name !== "" && (colon < 0 || TAG.test(last.slice(colon + 1)));
}
