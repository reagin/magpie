import { get } from "./client";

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

export type RequestRow = {
  t: string;
  agent: string;
  agentName: string;
  provider: string;
  providerName: string;
  icon?: string;
  model: string;
  in: number;
  out: number;
  cache_read: number;
  ms: number;
  status: number;
  err?: string;
  cost: number;
  priced: boolean;
  callerKeyName?: string;
  callerKeyLabel?: string;
  kind?: string;
  ep?: string;
};

export type Named = { id: string; name: string; icon?: string };

export type Ledger = Totals & {
  period: string;
  rows: RequestRow[];
  offset: number;
  total: number;
  bucket: string;
  series: Bucket[];
  providers: Named[];
};

export type LedgerQuery = { period: Period; offset?: number; limit?: number; provider?: string; failed?: boolean };

export function getRequests(q: LedgerQuery, signal?: AbortSignal) {
  return get<Ledger>("usage/requests", { period: q.period, offset: q.offset, limit: q.limit, provider: q.provider, failed: q.failed ? "1" : undefined }, signal);
}

// the CSV of every row the list shows, all its pages
export function requestsCSV(q: LedgerQuery): string {
  const u = new URLSearchParams({ period: q.period });
  if (q.provider) u.set("provider", q.provider);
  if (q.failed) u.set("failed", "1");
  return `/admin/api/usage/requests.csv?${u}`;
}
