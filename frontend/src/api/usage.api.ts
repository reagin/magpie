import { get, getWithHeaders, post } from "./client";

// Period is a preset, a rolling window ending now ("last:24h"), or days
// picked as "2026-10-01..2026-10-07", both included (usageapi.PeriodOf)
export type Period = "today" | "7d" | "30d" | "all" | `last:${string}` | `${string}..${string}`;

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
  // a session: the one the agent named, or the conversation the gateway
  // found (the context page's sessions)
  session?: string;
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
    session: f.session,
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

// Slice is the period's calls of one agent, model, provider, provider
// key, gateway key, account or session (usage.Group): a provider key's
// and a session's come without a name, an agent's and a session's with
// when they last called; decides marks a decision model's, or a
// provider's that only decides
// own are the calls of it magpie made itself, not an agent (an account's:
// account names it)
export type Slice = Totals & { id: string; name?: string; sub?: string; icon?: string; provider?: string; model?: string; providerKeyId?: string; providerKeyName?: string; agent?: string; last?: string; decides?: boolean; account?: string; own?: { calls: number; tokens: number; cost: number } };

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
  providerKeys: Slice[];
  sessions: Slice[];
  sessionCount: number;
};

export function getUsage(period: Period, signal?: AbortSignal) {
  return get<UsageState>("usage", { period, tz: timeZone }, signal);
}

// clearUsage forgets the calls recorded so far: all of them, or one
// provider's model's
export function clearUsage(only?: { provider: string; model: string }) {
  return post<{ ok: boolean }>("usage/clear", only ? { Provider: only.provider, Model: only.model } : {});
}

// Price is what a model costs, in USD per million tokens
export type Price = { input: number; output: number; cache_read: number; cache_write: number };
// ModelPrice is a model's price from any provider not priced for it: the
// user's, and its maker's list price, shown while none is set
export type ModelPrice = { model: string; price: Price | null; maker?: Price };

export function getModelPrice(model: string, signal?: AbortSignal) {
  return get<ModelPrice>("model-price", { model }, signal);
}

// setModelPrice sets the model's price, or takes it away with null
export function setModelPrice(model: string, price: Price | null) {
  return post<ModelPrice>("model-price", { model, price });
}

// QuotaWindow is one allowance a subscription account reports: used is a
// percent; a text window is its display alone; startsAt is when it began,
// where its length is known; runsOut of what is left, in unit, is lost at
// runsOutAt, apart from the reset (credits that come in packages); aside
// is a window shown beside the account's own (a pool's), not its allowance;
// amount of limit is its own count in unit; holds is what the whole window
// comes to at the period's pace (its tokens and their API price), holdsWhy
// why there is no such estimate
export type QuotaWindow = { name: string; used: number; unlimited?: boolean; startsAt?: string; resetsAt?: string; notReadSince?: string; display?: string; text?: boolean; aside?: boolean; unit?: string; runsOutAt?: string; runsOut?: number; amount?: number; limit?: number; holds?: WindowHolds; holdsWhy?: string; pool?: string; family?: string; period?: number };
export type WindowHolds = { tokens: number; cost?: number; baseCost?: number; priced: boolean };
// ResetCredits are a ChatGPT account's reset cards: how many, the soonest
// to lapse, and each one's lapse
export type ResetCredits = { count: number; until?: string; each?: { until?: string }[]; byWindow?: boolean };
// ResetUse is a reset magpie used: when, and why (week, expiring, else by hand)
export type ResetUse = { at: string; why: string };
// DailyCredits are a window's credits used each day as magpie counted
// them since it began (since, a day); unit a currency where they are money
export type DailyCredits = { since: string; days: { day: string; used: number }[]; window?: string; unit?: string };
// BalanceTrend is a balance over time, and a line fitted through it since
// the last top-up: from fitStart at fitFrom to fitNow, perDay a day, empty
// at runsOut
export type BalanceTrend = { points: { at: string; amount: number }[]; fitFrom?: string; fitStart?: number; fitNow?: number; perDay?: number; runsOut?: string; currency?: string };
// Allowance is a subscription account's allowances, or a key's balance
// (provider.SubscriptionQuota): until is when the plan's paid time ends,
// which renew says it renews at ("auto"), or not ("off"); held is a
// ChatGPT account the Codex app sends nothing to now; off an account its
// provider turned off or paused; readAt when what it shows was read
// alias is the name the user gave the account, seat its seat in a team
// plan, key a key's fingerprint; readDeferred says the card wasn't read
// again this time; signInEnds when a Claude account's sign-in ends, soon or
// past; lastServedAt when it last answered a request
export type Allowance = { provider: string; name: string; icon: string; plan?: string; user?: string; alias?: string; seat?: string; key?: string; windows: QuotaWindow[]; balance?: string; until?: string; renew?: string; held?: boolean; off?: boolean; error?: string; readError?: string; asOf?: string; readAt?: string; readDeferred?: boolean; resets?: ResetCredits; resetsUsed?: ResetUse[]; signInEnds?: string; lastServedAt?: string; daily?: DailyCredits; moreDaily?: DailyCredits[]; balanceTrend?: BalanceTrend };

// getAllowances is every card, and whether a read under way will replace
// one of them (X-Magpie-Reading), for the page to ask again once it has
// landed. asked is the user's own read (the Usage or Providers page
// opened, or every page refreshed by hand: all, which runs each saved
// Claude account's /usage too): the vendors are asked even while
// allowances are read only when asked, where otherwise what was read last
// comes back.
export async function getAllowances(asked: false | { all: boolean }, signal?: AbortSignal) {
  const { body, headers } = await getWithHeaders<Allowance[]>("usage/quotas", asked ? { asked: "1", all: asked.all ? "1" : undefined } : undefined, signal);
  return { cards: body, reading: headers.get("X-Magpie-Reading") === "1" };
}

// QuotaLine is what was left of one window over time, a reading a point:
// left a percent, start and resetsAt the cycle it was read in
export type QuotaPoint = { at: string; left: number; start?: string; resetsAt?: string };
export type QuotaLine = { name: string; points: QuotaPoint[] };
export type QuotaHistory = { provider: string; user: string; lines: QuotaLine[] };

// getQuotaHistory is every account's windows over the days back
export function getQuotaHistory(days: number, signal?: AbortSignal) {
  return get<QuotaHistory[]>("usage/quotas/history", { days: String(days) }, signal);
}

// spendCodexReset spends one of a ChatGPT account's reset cards, which
// starts its windows over now
export function spendCodexReset(provider: string, user: string) {
  return post<unknown>("usage/codex-reset", { provider, user });
}

// warmNow sends one tiny request on an account whose 5-hour window isn't
// running, which starts it now
export function warmNow(agent: string, user: string) {
  return post<{ ok: boolean }>("warm-now", { agent, user });
}

// refreshAllowance reads one card again, a provider's, or one account's
// or key's of it (user); the answer is every card
export function refreshAllowance(provider: string, user?: string) {
  return post<Allowance[]>("usage/quotas/refresh", {}, { provider, user });
}
