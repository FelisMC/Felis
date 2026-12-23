
// Contiguous matches score highest, then tight early subsequences; -1 is no match.
export function fuzzyScore(text: string, query: string): number {
  const t = text.toLowerCase();
  const q = query.toLowerCase();
  if (!q) return 0;
  if (!t) return -1;
  const idx = t.indexOf(q);
  if (idx !== -1) {
    // A substring hit scores 1000, more when it is early or starts a word.
    const atBoundary = idx === 0 || /[-_.@/\s]/.test(t[idx - 1]);
    return 1000 - idx + (atBoundary ? 100 : 0);
  }
  // Subsequence fallback: every query char must appear in order; reward adjacency.
  let cursor = 0;
  let score = 0;
  let run = 0;
  for (const ch of q) {
    const found = t.indexOf(ch, cursor);
    if (found === -1) return -1;
    run = found === cursor ? run + 1 : 0;
    score += 1 + run * 2;
    cursor = found + 1;
  }
  return score;
}

// Every term must match at least one field; terms must be split and lowercased.
export function matchScore(fields: string[], terms: string[]): number {
  let total = 0;
  for (const term of terms) {
    let best = -1;
    for (const f of fields) {
      const s = fuzzyScore(f, term);
      if (s > best) best = s;
    }
    if (best < 0) return -1;
    total += best;
  }
  return total;
}
