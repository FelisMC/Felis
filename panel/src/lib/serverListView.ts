const VIEW_KEY = "felis-servers-view";

/** saveServerListView keeps the search, filters, order and page of the server list for this tab. */
export function saveServerListView(params: URLSearchParams): void {
  try {
    sessionStorage.setItem(VIEW_KEY, params.toString());
  } catch {
    /* storage unavailable */
  }
}

/** serverListPath leads back to the server list as it was last shown in this tab. */
export function serverListPath(): string {
  try {
    const saved = sessionStorage.getItem(VIEW_KEY);
    return saved ? `/servers?${saved}` : "/servers";
  } catch {
    return "/servers";
  }
}

export function clearServerListView(): void {
  try {
    sessionStorage.removeItem(VIEW_KEY);
  } catch {
    /* storage unavailable */
  }
}
