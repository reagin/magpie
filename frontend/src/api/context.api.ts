import { ApiError, get } from "./client";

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

// PromptPiece is a piece of a prompt's item (gateway.PromptPiece): a
// message by its role, a tool called or defined, an image, or a sealed
// piece only its size is known of
export type PromptPiece = { role?: string; name?: string; text?: string; size?: number; src?: string };
export type PromptEntry = PromptItem & { pieces?: PromptPiece[] };

// PromptText is a part of a request's prompt, item by item; the one item
// asked for carries its pieces
export type PromptText = { id: number; kind: string; items: PromptEntry[]; kept: number; from?: string };

// PromptReply is the reply to a request, in pieces; cut when only its
// start was kept
export type PromptReply = { id: number; pieces: PromptPiece[]; cut?: boolean; from: string };

// a request's text is read from the gateway while it keeps the request,
// else from the archive of the day it was made
export function getPromptText(id: number, kind: string, item: number | undefined, day: string, signal?: AbortSignal) {
  return get<PromptText>("context/text", { id, kind, item, day }, signal);
}

// getTurns is the conversation's every turn with its text, oldest first,
// each tool's result after the call it answers
export function getTurns(id: number, day: string, signal?: AbortSignal) {
  return get<PromptText>("context/text", { id, kind: "chat", item: "all", day }, signal);
}

export function getReply(id: number, day: string, signal?: AbortSignal) {
  return get<PromptReply>("context/reply", { id, day }, signal);
}

// goneOf is why a request's text can't be read, as the server says it
// (hidden, off, missing, cut, unread); "" for any other failure
export function goneOf(err: unknown): string {
  if (!(err instanceof ApiError) || err.status !== 404) return "";
  const b = err.body;
  return typeof b === "object" && b && "archive" in b && typeof b.archive === "string" ? b.archive : "";
}
