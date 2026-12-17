import type { LedgerFilter, Period } from "@/api/usage.api";

// The two places the pages lead to for a closer look: the Requests page
// showing the calls a filter keeps, and the Routing page showing one
// route. Every page links to them by these, so their addresses are
// written in one place.

// RequestsLink is what the Requests page shows: the period and the
// ledger's filter, failed and retried as its status
export type RequestsLink = Omit<LedgerFilter, "failed" | "retried"> & { period?: Period; status?: "failed" | "retried" };

// the address parameters of the Requests page's filter, in the order its
// chips are drawn
export const requestsParams = ["day", "route", "agent", "provider", "model", "callerKey", "account", "session", "purpose", "q"] as const;

export function requestsHref(l: RequestsLink): string {
  const u = new URLSearchParams();
  if (l.period) u.set("period", l.period);
  for (const k of requestsParams) if (l[k]) u.set(k, l[k]);
  if (l.status) u.set("status", l.status);
  const q = u.toString();
  return q ? `/usage/requests?${q}` : "/usage/requests";
}

// the day a time falls on in the reader's zone, as the ledger and the
// route history name days (YYYY-MM-DD)
export function dayOf(t: string | number | Date): string {
  const d = new Date(t);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

// requestHref is one request's whole story, on the Requests page over
// the requests of its day: by its route, and the day that finds the route
// in the history once the gateway no longer holds it
export function requestHref(id: number, time: string | number | Date): string {
  const day = dayOf(time);
  const period = day === dayOf(Date.now()) ? "today" : `${day}..${day}`;
  return `/usage/requests?${new URLSearchParams({ period, req: String(id), at: day })}`;
}

// routeHref is the Routing page showing one route; its day finds it in
// the history once the gateway no longer holds it
export function routeHref(id: number, time?: string | number | Date): string {
  const u = new URLSearchParams({ route: String(id) });
  if (time) u.set("day", dayOf(time));
  return `/routing?${u}`;
}
