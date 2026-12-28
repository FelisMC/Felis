// The same ranges as is_private_ipv4 in deploy/install.sh.
const PRIVATE_IPV4 = /^(10|192\.168|172\.(1[6-9]|2\d|3[01])|100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7]))\.[\d.]+$/;
const LOOPBACK = /^(localhost|127\.[\d.]+|\[::1\])$/;

/** isPrivateLink says whether only devices on the host's own network can open a link. */
export function isPrivateLink(link: string): boolean {
  return PRIVATE_IPV4.test(new URL(link).hostname);
}

/** setupLinkFor uses the current page's address when the configured one is private and the page was opened from outside. */
export function setupLinkFor(minted: { url: string; token: string }, page: Pick<Location, "origin" | "hostname">): string {
  const here = `${page.origin}/setup#${new URLSearchParams({ token: minted.token })}`;
  if (!minted.url) return here;
  const openedLocally = PRIVATE_IPV4.test(page.hostname) || LOOPBACK.test(page.hostname);
  return isPrivateLink(minted.url) && !openedLocally ? here : minted.url;
}
