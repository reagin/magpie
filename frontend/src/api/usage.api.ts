import { get, post } from "./client";

export type Period = "today" | "7d" | "30d" | "all";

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
};

export type Named = { id: string; name: string; icon?: string };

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
  providers: Named[];
};

export type LedgerQuery = { period: Period; offset?: number; limit?: number; provider?: string; failed?: boolean; retried?: boolean };

export function getRequests(q: LedgerQuery, signal?: AbortSignal) {
  return get<Ledger>("usage/requests", { period: q.period, offset: q.offset, limit: q.limit, provider: q.provider, failed: q.failed ? "1" : undefined, retried: q.retried ? "1" : undefined }, signal);
}

// the CSV of every row the list shows, all its pages
export function requestsCSV(q: LedgerQuery): string {
  const u = new URLSearchParams({ period: q.period });
  if (q.provider) u.set("provider", q.provider);
  if (q.failed) u.set("failed", "1");
  if (q.retried) u.set("retried", "1");
  return `/admin/api/usage/requests.csv?${u}`;
}

// Slice is the period's calls of one agent, model, provider, gateway key
// or account: timed of them had a first token, ttft_ms in all
export type Slice = Totals & { id: string; name: string; sub?: string; icon?: string; canceled?: number; timed?: number; ttft_ms?: number };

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
  return get<UsageState>("usage", { period }, signal);
}

// clearUsage forgets every call recorded so far
export function clearUsage() {
  return post<{ ok: boolean }>("usage/clear", {});
}
