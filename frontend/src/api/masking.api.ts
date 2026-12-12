import { get, post } from "./client";

// Count is a kind, agent or provider and the places masked under it
export type Count = { name: string; n: number; distinct: number };

// Seen is a value masked in the period: its placeholder, kind, the
// finder that found it (rule, yours, word, model, known), what it starts
// with and its length; never the value itself
export type Seen = { p: string; kind: string; by: string; head?: string; len: number; n: number; requests: number; last: string };

export type MaskingSummary = {
  requests: number;
  n: number;
  distinct: number;
  blocked?: number;
  kinds: Count[];
  by: Record<string, number>;
  values: Seen[];
  days: { day: string; requests: number; n: number; distinct: number }[];
};

// MaskValue is a value a request had masked (maskrec.Value)
export type MaskValue = { p: string; k: string; b: string; h?: string; l: number; n: number; a?: string };

// MaskRecord is one request masking changed (maskrec.Record)
export type MaskRecord = { key: string; t: string; what: string; agent?: string; provider?: string; model?: string; n: number; values?: MaskValue[]; blocked?: boolean; hits?: string[] };

export const maskingKey = ["masking"] as const;

// what masking changed in the last days: the requests it masked, the
// values it replaced, how many were different, by kind and finder
export function getMaskingSummary(days: number, signal?: AbortSignal) {
  return get<MaskingSummary>("masking/summary", { days }, signal);
}

export type RecordsQuery = { kind?: string; by?: string; blocked?: boolean; q?: string; before?: string; limit?: number };

export function getMaskingRecords(f: RecordsQuery, signal?: AbortSignal) {
  return get<{ records: MaskRecord[]; more: boolean; unknown?: boolean }>("masking/records", { kind: f.kind, by: f.by, blocked: f.blocked ? "1" : undefined, q: f.q, before: f.before, limit: f.limit }, signal);
}

// clearMasking forgets every record of what masking changed
export function clearMasking() {
  return post<{ cleared: boolean }>("masking/clear", {});
}
