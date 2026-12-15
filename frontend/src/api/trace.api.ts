import type { Prompt } from "./context.api";
import { ApiError, get, post } from "./client";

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
  // what the routing weighed it by: known says the vendor told what is
  // left, used the percent of it used, pace the percent a hour it can
  // spend until due; tokens it served lately; its first token's ms and
  // speed lately; its model's price there now (USD a million tokens);
  // free that it costs nothing, expires when a free one's quota is lost
  known?: boolean;
  used?: number;
  pace?: number;
  due?: string;
  tokens?: number;
  lateTtft?: number;
  lateTps?: number;
  price?: { input: number; output: number; cacheRead?: number; peak?: boolean };
  free?: boolean;
  expires?: string;
  balance?: number;
  unit?: string;
  // why one was left out of the request: the user set it not to serve
  // the model; it takes no other model's request; the gateway key, or
  // a routing group (heldBy), may not use it; it is kept off the agents'
  // list; it is past the cap set on it; it has no credits left
  barred?: boolean;
  standIn?: boolean;
  held?: boolean;
  heldBy?: string;
  unlisted?: boolean;
  pastCap?: boolean;
  noCredits?: boolean;
  // held at the usage cap set on it: the cap in percent, the window that
  // holds it (capOwn when the cap is that window's own, not the
  // account's), the points its next turn is taken to spend when held
  // short of the cap, a cap at a fixed amount (capCount of capAmount, in
  // capUnit), and what it is set to spend past 100% that the cap holds
  // it before ("credits", "extra usage")
  capped?: number;
  capWindow?: string;
  capOwn?: boolean;
  capTurn?: number;
  capAmount?: number;
  capCount?: number;
  capUnit?: string;
  capSpends?: string;
  planPeak?: string;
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
  capHeld?: Weighed;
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
  // left: those weighed and left out, each with why (Weighed's flags)
  left?: Weighed[];
  // affinity: the conversation's, and whether its last answerer was put
  // first (kept) and why: session, turn or cache
  affinity?: { mode: string; kept?: boolean; last?: string; why?: string };
  // what the prompt held, by part (the Context page's Prompt); the
  // conversation and the client's session it is of; what the call is for
  // when it is not the conversation's own turn
  prompt?: Prompt;
  conv?: string;
  session?: string;
  kind?: string;
  // what masking swapped in it before it went; key finds its record
  masked?: { n: number; distinct: number; warned?: number; kinds?: Record<string, number>; key?: string };
  // where the request archive keeps it, when it does
  archive?: string;
  effort?: string;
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

// Tally is what one account or key did today (gateway.Tally): tried and
// answered, its failures by kind, its last answer (ms) and how its
// latest try left it
export type Tally = { id: string; provider: string; name?: string; icon?: string; who?: string; user?: string; kind: string; model?: string; tried: number; ok: number; fails?: Record<string, number>; last?: number; models?: string[]; rest?: Rest };

// History is the days the gateway kept routes of, and a day's routes;
// with no day, today's tallies instead
export type History = { days: { day: string; requests: number }[]; routes: TraceRoute[] | null; cut: boolean; tallies?: Record<string, Tally> };

export function getHistory(day: string | undefined, signal?: AbortSignal) {
  return get<History>("gateway/history", { day }, signal);
}

// unrest lets a resting account or key be asked again now
export function unrest(key: string) {
  return post<{ lifted: boolean }>("gateway/unrest", { key });
}

type Headers = Record<string, string[]>;
// Call is a request's text as the gateway kept it: the agent's request
// and the reply, cut when long, and the headers both ways, masked;
// hidden when keeping request text is off
export type Call = {
  hidden?: boolean;
  requestBody?: string;
  responseBody?: string;
  requestTruncated?: boolean;
  responseTruncated?: boolean;
  headers?: { request?: Headers; response?: Headers; upstream?: { method: string; url: string; status?: number; ms?: number; proto?: string; request?: Headers; response?: Headers }[] };
};

export function getCall(route: number, signal?: AbortSignal) {
  return get<Call>("gateway/call", { route }, signal);
}

// Archived is a call as the request archive keeps it: the agent's
// request and the reply, a body left out when it is too large to show
type ArchivedPart = { headers?: Headers; body: string; truncated?: boolean; omitted?: boolean };
type Archived = { request?: ArchivedPart; response?: ArchivedPart; large?: boolean };

// CallText is a request's text as the page reads it: from the gateway
// while it keeps the call, else from the request archive; gone when
// neither has it, large when the archive's copy is too large to show
export type CallText = Call & { from: "gateway" | "archive"; gone?: boolean; large?: boolean };

// getCallText reads a request's text from the gateway's recent calls,
// else from the archive where the route says it is ("<date>/<id>")
export async function getCallText(route: number, archive: string | undefined, signal?: AbortSignal): Promise<CallText> {
  try {
    return { ...(await getCall(route, signal)), from: "gateway" };
  } catch (e) {
    if (!(e instanceof ApiError) || e.status !== 404) throw e;
  }
  if (!archive) return { from: "gateway", gone: true };
  const [date, id] = archive.split("/");
  const a = await get<Archived>("archive", { date, id }, signal);
  const body = (p?: ArchivedPart) => (p?.omitted ? undefined : p?.body);
  return {
    from: "archive",
    large: a.large || !!a.request?.omitted || !!a.response?.omitted,
    requestBody: body(a.request),
    responseBody: body(a.response),
    requestTruncated: a.request?.truncated,
    responseTruncated: a.response?.truncated,
    headers: { request: a.request?.headers, response: a.response?.headers },
  };
}

// getRoute reads one route: from the gateway while it holds it, else from
// the history of its day (YYYY-MM-DD, a day either side is looked in too)
export function getRoute(id: number, day: string | undefined, signal?: AbortSignal) {
  return get<TraceRoute>("gateway/route", { id, day }, signal);
}
