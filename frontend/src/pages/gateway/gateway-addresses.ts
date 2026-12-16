import type { GatewayState } from "@/api/providers.api";

// Address is one place clients reach the gateway, and who it is for
export type Address = { url: string; who: string };

const loopback = /^(localhost|127\.|\[::1\]$)/;

// gatewayAddresses are where clients reach the gateway, the likeliest
// first: MAGPIE_PUBLIC_URL; the address this page was opened at, as the
// admin page is served on the gateway's own port; the network's, unless
// they are a container's own, which no other machine reaches; the host's
// that other containers use; and loopback on the machine it runs on last,
// which a client in Docker's host or elsewhere can't use.
export function gatewayAddresses(g: GatewayState | undefined): Address[] {
  if (!g) return [];
  const out: Address[] = [];
  const add = (url: string | undefined, who: string) => {
    const u = url?.replace(/\/+$/, "");
    if (u && !out.some((a) => a.url === u)) out.push({ url: u, who });
  };
  const net = (u: string) => (g.lanPublic?.includes(u) ? "公网" : "局域网");
  if (g.publicURL) add(g.publicURL, /^https?:\/\/[\d.]+(:\d+)?$/.test(g.publicURL) ? net(g.publicURL) : "公开地址");
  if (!loopback.test(location.hostname)) add(location.origin, "本页的地址");
  if (!g.container) for (const u of g.lanURLs ?? []) add(u, net(u));
  add(g.containerHost, "同一主机上的其他容器");
  add(g.url, "本机");
  return out;
}
