import { get, post } from "./client";

export type Period = "today" | "7d" | "30d" | "all";

// timeZone is the reader's zone, sent with every read of the usage, so the
// days and hours the server cuts are the reader's own (usage.Zone: a zone
// set in Settings wins over it)
export const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone;

// LedgerFilter is what the ledger keeps of a period (usageapi.FilterOf):
// a day of it (YYYY-MM-DD), a route's calls, and those of an agent,
// provider, model, gateway key, account or purpose; q looks for its words
// in a call's models, provider, session, keys and account; failed keeps
// the failed calls, retried those answered after a failed try.
export type LedgerFilter = {
  day?: string;
  route?: string;
  agent?: string;
  provider?: string;
  model?: string;
  callerKey?: string;
  account?: string;
  purpose?: string;
  q?: string;
  failed?: boolean;
  retried?: boolean;
};

// the filter's parameters as the ledger reads them, with the reader's zone
function ledgerParams(period: Period, f: LedgerFilter) {
  return {
    period,
    tz: timeZone,
    day: f.day,
    route: f.route,
    agent: f.agent,
    provider: f.provider,
    model: f.model,
    callerKey: f.callerKey,
    account: f.account,
    purpose: f.purpose,
    q: f.q,
    failed: f.failed ? "1" : undefined,
    retried: f.retried ? "1" : undefined,
  };
}

export type Totals = {
  calls: number;
  errors: number;
  // retried: answered after a try that failed first; canceled: given up
  // by the agent before an answer; loops: errors magpie ended for looping
  retried?: number;
  canceled?: number;
  loops?: number;
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
  // the prompt tokens of calls whose vendor counted no cache, left out of
  // a hit rate
  cache_unknown?: number;
  reasoning: number;
  cost: number;
  unpriced: number;
  // the streamed answers whose first token was timed, ttft_ms their sum;
  // decode_out tokens written over decode_ms by decode_n of them
  timed?: number;
  ttft_ms?: number;
  decode_ms?: number;
  decode_out?: number;
  decode_n?: number;
  up_bytes?: number;
  down_bytes?: number;
};

// Part is one provider's, agent's, model's or key's share of a point of
// the chart (usage.Part): tps the median speed of its answers
export type Part = { calls: number; tokens: number; cost: number; timed?: number; ttft_ms?: number; decode_ms?: number; decode_out?: number; tps?: number; up_bytes?: number; down_bytes?: number };

export type Bucket = Totals & { label: string; time: string; by?: Record<string, Record<string, Part> | undefined> };

// hitRate is the share of the prompt the vendor read from its cache, of
// the calls whose vendor counted it; null when there is none
export function hitRate(t: Totals): number | null {
  const prompt = t.input + t.cache_read + t.cache_write - (t.cache_unknown ?? 0);
  return prompt > 0 ? t.cache_read / prompt : null;
}

// speedOf is how fast the timed answers wrote, in tokens a second; null
// when none was timed
export function speedOf(t: { decode_ms?: number; decode_out?: number }): number | null {
  return t.decode_ms && t.decode_out ? (t.decode_out * 1000) / t.decode_ms : null;
}

// ttftOf is the mean wait for the first token, in ms; null when none was timed
export function ttftOf(t: { timed?: number; ttft_ms?: number }): number | null {
  return t.timed && t.ttft_ms ? t.ttft_ms / t.timed : null;
}

// RequestRow is one call as the ledger lists it (usageapi.Row): icon is
// its agent's logo; req the model asked for, served the one that answered
export type RequestRow = {
  route_id?: number;
  t: string;
  agent: string;
  agentName: string;
  provider: string;
  providerName: string;
  icon?: string;
  model: string;
  req?: string;
  served?: string;
  host?: string;
  effort?: string;
  in: number;
  out: number;
  cache_read: number;
  cache_write?: number;
  cache_unknown?: boolean;
  ms: number;
  ttft_ms?: number;
  status: number;
  err?: string;
  err_type?: string;
  tries?: number;
  canceled?: boolean;
  cost: number;
  priced: boolean;
  callerKeyName?: string;
  callerKeyLabel?: string;
  kind?: string;
  ep?: string;
  rid?: string;
  // the upstream key or account that answered, as the provider names it
  providerKeyName?: string;
  providerAccount?: string;
  session?: string;
  client_ip?: string;
  // the model id it went out under, when another than model; the
  // provider an aggregator said answered behind it
  wire?: string;
  upstream?: string;
  reasoning?: number;
  stop?: string;
  // where its time went (usage.Record): magpie's own work and the masking
  // in it, the failed tries before, the wait for a slot, the try going
  // out, and the first text
  own_ms?: number;
  masking_ms?: number;
  retried_ms?: number;
  queued_ms?: number;
  sent_ms?: number;
  first_text_ms?: number;
  up_bytes?: number;
  down_bytes?: number;
  up_parts?: { system?: number; tools?: number; images?: number };
  access?: string;
};

export type Named = { id: string; name: string; icon?: string };

// LedgerGroup is a gateway key the period's calls came by (usageapi.Group)
export type LedgerGroup = Totals & { id: string; name: string; sub?: string; icon?: string };

// Account is a subscription account that answered calls in the period,
// with the name the user gave it and the providers it answered for
export type Account = { id: string; name?: string; providers: string[] };

// Share is the rows of one provider, agent or model (usageapi.Share)
export type Share = Totals & { id: string; name: string; icon?: string };

export type Ledger = Totals & {
  canceled?: number;
  timed?: number;
  ttft_ms?: number;
  period: string;
  rows: RequestRow[];
  offset: number;
  total: number;
  bucket: string;
  series: Bucket[];
  // what the filter menus offer: those with calls in the period
  providers: Named[];
  agents: Named[];
  callerKeys: LedgerGroup[];
  accounts: Account[];
  purposes: string[];
  // by is the rows told apart by provider, agent, model and model at
  // each provider (modelAt); the one a filter picks is of the rows
  // without that pick, so the others stay there to switch to
  by: Record<string, Share[] | undefined>;
  // provider is the one provider the filter keeps, whose currency its
  // costs are shown in when the currency is the provider's own
  provider?: string;
  // speeds: each model's median speed and wait for its first token, over
  // the streamed answers of speed_min output tokens or more; provider_speeds
  // the same at each provider, with how its tries went
  speeds: ModelSpeed[];
  provider_speeds: ProviderSpeed[];
  speed_min: number;
};

export type ModelSpeed = { model: string; name: string; asked?: string; requests: number; tps?: number; tps_n?: number; ttft_ms?: number; icon?: string };
export type ProviderSpeed = ModelSpeed & { provider: string; provider_name: string; tries: number; failed?: number; swapped?: number };

// Heatmap is the last 53 weeks a day each, of the calls a filter keeps
// (its day aside), only the days with calls, oldest first
export type Heatmap = { from: string; to: string; days: { date: string; calls: number; tokens: number; cost: number; unpriced?: number }[] };

export function getHeatmap(f: LedgerFilter, signal?: AbortSignal) {
  const { period: _, ...q } = ledgerParams("all", { ...f, day: undefined });
  return get<Heatmap>("usage/heatmap", q, signal);
}

export function getRequests(period: Period, f: LedgerFilter, page: { offset: number; limit: number }, signal?: AbortSignal) {
  return get<Ledger>("usage/requests", { ...ledgerParams(period, f), offset: page.offset, limit: page.limit }, signal);
}

// the CSV of every row the list shows, all its pages
export function requestsCSV(period: Period, f: LedgerFilter): string {
  const u = new URLSearchParams();
  for (const [k, v] of Object.entries(ledgerParams(period, f))) if (v) u.set(k, v);
  return `/admin/api/usage/requests.csv?${u}`;
}

// Slice is the period's calls of one agent, model, provider, gateway key
// or account: timed of them had a first token, ttft_ms in all
export type Slice = Totals & { id: string; name: string; sub?: string; icon?: string; provider?: string; model?: string; canceled?: number; timed?: number; ttft_ms?: number };

// UsageState is the gateway's summary of a period (usageapi.Usage)
export type UsageState = Totals & {
  period: string;
  canceled?: number;
  timed?: number;
  ttft_ms?: number;
  bucket: string;
  series: Bucket[];
  agents: Slice[];
  models: Slice[];
  providers: Slice[];
  callerKeys: Slice[];
  accounts: Slice[];
};

export function getUsage(period: Period, signal?: AbortSignal) {
  return get<UsageState>("usage", { period, tz: timeZone }, signal);
}

// clearUsage forgets every call recorded so far
export function clearUsage() {
  return post<{ ok: boolean }>("usage/clear", {});
}
