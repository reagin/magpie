import { get } from "./client";

export type Weighed = { id: string; provider: string; name: string; icon?: string; user?: string; model: string; kind: string };

export type Try = { id: string; model?: string; start: string; done: boolean; status?: number; ms?: number; entryWhy?: string; served?: string };

export type TraceRoute = {
  id: number;
  seq: number;
  time: string;
  agent: string;
  clientName?: string;
  callerKeyName?: string;
  model: string;
  provider: string;
  group?: { id: string; name: string };
  order: Weighed[];
  tries: Try[];
  done: boolean;
  status?: number;
  error?: string;
  canceled?: boolean;
  ms?: number;
  tokens?: number;
  out?: number;
  ttft?: number;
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
