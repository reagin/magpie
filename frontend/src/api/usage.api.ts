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
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
  reasoning: number;
  cost: number;
  unpriced: number;
};

export type Bucket = Totals & { label: string; time: string };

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
};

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
