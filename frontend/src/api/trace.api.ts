import { get } from "./client";

// Rest is how long an account or key sits out after a failure, and what
// said so (gateway.Rest).
export type Rest = { why: string; status: number; until: string; by: string; failures?: number; model?: string };

// Weighed is one the gateway weighed for a request: a provider, or one
// of its accounts or keys, with the model it would be asked for.
export type Weighed = {
  id: string;
  provider: string;
  name: string;
  icon?: string;
  who?: string;
  user?: string;
  kind: string; // provider, account or key
  model: string;
  routing: string;
  fallback?: boolean;
  rest?: Rest;
};

// TryNet is where a try's time went up to its reply's first byte, in ms
// (gateway.TryNet).
export type TryNet = {
  own?: number;
  before?: number;
  asks?: number;
  pool?: number;
  dns?: number;
  connect?: number;
  tls?: number;
  reused?: boolean;
  send?: number;
  wait?: number;
  head?: number;
};

export type Try = {
  id: string;
  model?: string;
  start: string;
  done: boolean;
  status?: number;
  ms?: number;
  ttft?: number;
  served?: string;
  fail?: string;
  error?: string;
  rest?: Rest;
  again?: number; // ms waited before it was asked again, the last one left
  kept?: boolean;
  gone?: boolean;
  queued?: number;
  net?: TryNet;
  sentBy?: string;
  entry?: string;
  entryWhy?: string;
};

// RouteUsage is a billable try's token tiers.
export type RouteUsage = { provider: string; model: string; in?: number; out?: number; cache_read?: number; cache_write?: number; cache_unknown?: boolean };

export type TraceRoute = {
  id: number;
  seq: number;
  time: string;
  agent: string;
  agentName: string;
  agentIcon?: string;
  clientName?: string;
  callerKeyName?: string;
  model: string;
  provider: string;
  group?: { id: string; name: string; routing: string; members?: string[] };
  order: Weighed[];
  tries: Try[];
  done: boolean;
  status?: number;
  error?: string;
  fail?: string;
  canceled?: boolean;
  ms?: number;
  tokens?: number;
  out?: number;
  ttft?: number;
  masking?: number;
  served?: string;
  usage?: RouteUsage[];
  cost: number;
  priced: boolean;
};

export type Trace = {
  seq: number;
  routes: TraceRoute[];
  totals: { requests: number; rerouted: number; errors: number };
  ids?: number[];
  mine: boolean;
};

// the gateway's recent routes: those changed since after, waited for
// (up to 25s) when wait is set and nothing changed yet
export function getTrace(after: number, wait: boolean, signal?: AbortSignal) {
  return get<Trace>("gateway/trace", { after, wait: wait ? 1 : undefined }, signal);
}

// getRoute reads one route: from the gateway while it holds it, else from
// the history of its day (YYYY-MM-DD, a day either side is looked in too)
export function getRoute(id: number, day: string | undefined, signal?: AbortSignal) {
  return get<TraceRoute>("gateway/route", { id, day }, signal);
}
