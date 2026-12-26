export const sameValue = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** rebase takes over newly stored values for every field that still equals the one it started from. */
export function rebase<T extends object>(edited: T, stored: T, next: T): T {
  const kept = (Object.keys(next) as (keyof T)[]).filter((key) => !sameValue(edited[key], stored[key]));
  return { ...next, ...Object.fromEntries(kept.map((key) => [key, edited[key]])) };
}
