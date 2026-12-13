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
  // places a value was put back in the reply, and those it wasn't
  putBack?: number;
  notPutBack?: number;
  kinds: Count[];
  by: Record<string, number>;
  agents: Count[];
  providers: Count[];
  values: Seen[];
  days: { day: string; requests: number; n: number; distinct: number }[];
};

// MaskValue is a value a request had masked (maskrec.Value); known when
// the masker still knows what it stood for
export type MaskValue = { p: string; k: string; b: string; h?: string; l: number; n: number; a?: string; known?: boolean };

// MaskRecord is one request masking changed (maskrec.Record), with its
// route in the trace where it has one
export type MaskRecord = { key: string; t: string; route?: number; what: string; agent?: string; session?: string; provider?: string; model?: string; n: number; values?: MaskValue[]; blocked?: boolean; hits?: string[]; back?: Record<string, number> };

export const maskingKey = ["masking"] as const;

// what masking changed in the last days: the requests it masked, the
// values it replaced, how many were different, by kind and finder
export function getMaskingSummary(days: number, signal?: AbortSignal) {
  return get<MaskingSummary>("masking/summary", { days }, signal);
}

export type RecordsQuery = { kind?: string; by?: string; agent?: string; provider?: string; blocked?: boolean; q?: string; before?: string; limit?: number };

export type RecordsPage = { records: MaskRecord[]; more: boolean; unknown?: boolean };

export function getMaskingRecords(f: RecordsQuery, signal?: AbortSignal) {
  return get<RecordsPage>("masking/records", { kind: f.kind, by: f.by, agent: f.agent, provider: f.provider, blocked: f.blocked ? "1" : undefined, q: f.q, before: f.before, limit: f.limit }, signal);
}

// getMaskedSent is the request as it went to the vendor, masked
export function getMaskedSent(key: string, signal?: AbortSignal) {
  return get<{ body: string }>("masking/sent", { key }, signal);
}

// getMaskedValue is what a placeholder stood for, while the masker knows
export function getMaskedValue(p: string) {
  return get<{ value: string }>("masking/value", { p });
}

// allowMasked has the value a placeholder stood for never masked again:
// it joins Settings › Privacy's list of values left as they are
export function allowMasked(p: string) {
  return post<unknown>("masking/allow", { p });
}

// PreviewHit is a value the preview found: its kind, finder, what is
// done with it, its placeholder and shape
export type PreviewHit = { kind: string; by: string; action?: string; placeholder: string; head?: string; len: number };

// previewMasking is a text as masking would send it, without sending it
// or keeping a record
export function previewMasking(text: string) {
  return post<{ text: string; hits: PreviewHit[]; off: boolean }>("masking/preview", { text });
}

// clearMasking forgets every record of what masking changed
export function clearMasking() {
  return post<{ cleared: boolean }>("masking/clear", {});
}
