import { get } from "./client";

// PromptItem is one thing a part of a prompt holds (gateway.PromptItem): a
// file, a tool, a turn; n how many it gathers
export type PromptItem = { name: string; tag?: string; n?: number; tokens: number };
export type PromptPart = { kind: string; tokens: number; items?: PromptItem[] };
// Prompt is what a request's prompt held, as the gateway read it
// (gateway.Prompt): counted when the vendor counted its tokens
export type Prompt = { window?: number; tokens: number; counted?: boolean; held?: boolean; turns?: number; parts: PromptPart[] };

export type CtxPoint = { id: number; time: string; tokens: number; window?: number; cache?: number; cache_unknown?: boolean };

export type CtxSession = {
  agent: string;
  key: string;
  title?: string;
  model: string;
  first: string;
  last: string;
  requests: number;
  peak: number;
  window: number;
  compacts?: number;
  latest: Prompt | null;
  latestId: number;
  points: CtxPoint[];
};

export type CtxScore = { key: string; points: number; most: number };
export type CtxTag = { key: string; tone: "good" | "warn" | "info"; value?: number };

export type CtxAgent = {
  agent: string;
  requests: number;
  sessions: number;
  errors: number;
  calls: number;
  median: number;
  p90: number;
  baseline: number;
  window: number;
  cache: number;
  growth: number;
  peakFill: number;
  compacts: number;
  shares: Record<string, number>;
  mcp: number;
  score: number;
  scores: CtxScore[];
  tags: CtxTag[];
  models: string[];
  latestId: number;
  latestTime: string;
  clients?: string[];
};

// ContextState is each agent's use of its context windows over the days
// asked for, and its sessions', the latest first; names the agents' names
// and logos
export type ContextState = {
  days: number;
  agents: CtxAgent[];
  sessions: CtxSession[];
  names: Record<string, { name: string; icon?: string }>;
};

export const contextKey = ["context"];

export function getContext(days: number, signal?: AbortSignal): Promise<ContextState> {
  return get<ContextState>("context", { days }, signal);
}
