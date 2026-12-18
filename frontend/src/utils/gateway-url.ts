// isLoopback: host names this computer only
export const isLoopback = (host: string) => /^(localhost|127(\.\d+){3}|\[::1\]|::1)$/i.test(host);

// gatewayURL is where an agent reaches the gateway, as every page shows
// and copies it: the address the server names (MAGPIE_PUBLIC_URL, else
// its own), unless that is loopback while this page is open from another
// machine, whose own origin then reaches it, as the admin page is served
// on the gateway's port or through the proxy in front of it.
export function gatewayURL(named: string | undefined): string {
  const u = named?.replace(/\/+$/, "") ?? "";
  if (!u) return "";
  try {
    if (isLoopback(new URL(u).hostname) && !isLoopback(location.hostname)) return location.origin;
  } catch {
    /* not a URL: shown as it came */
  }
  return u;
}
