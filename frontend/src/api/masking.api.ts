import { get } from "./client";

export type MaskingSummary = { requests: number; n: number; distinct: number; days: { day: string; requests: number; n: number; distinct: number }[] };

export const maskingSummaryKey = ["masking", "summary"] as const;

// what masking changed today: the requests it masked, the values it
// replaced, and how many of them were different
export function getMaskingSummary(signal?: AbortSignal) {
  return get<MaskingSummary>("masking/summary", undefined, signal);
}
