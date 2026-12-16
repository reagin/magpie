import { get, post } from "./client";

export type Spend = { calls: number; tokens: number; cost: number; unpriced?: boolean };

// KeyUse is how much of one of a key's limits its period has used
// (budget.Status): the caps, what is left of them, and spent once out
export type KeyUse = { period: string; days?: number; hours?: number; start: string; reset: string; calls: number; tokens: number; cost: number; tokenLimit?: number; costLimit?: number; tokensLeft: number; costLeft: number; spent: boolean; models?: string[] };

// KeyLimit is one of a key's limits as it is kept (access.Limit): its
// window, a calendar one, a cycle of hours or days, all time, or an
// account's; its caps in tokens and US dollars, 0 for none; and the
// models it counts, none for every call of the key
export type KeyLimit = {
  period: "day" | "week" | "month" | "hours" | "days" | "total" | "account";
  hours?: number;
  days?: number;
  tokens?: number;
  cost?: number;
  cacheReads?: boolean;
  models?: string[];
  account?: string;
  accountWindow?: string;
  usedPct?: number;
};

export type GatewayKey = {
  id: string;
  name: string;
  off?: boolean;
  masked?: string;
  models?: string[];
  // its end, and whether it was given by hand (kept listed once past)
  expires?: string;
  renewable?: boolean;
  // its limits as kept, the first and the rest, and its requests at once
  limit?: KeyLimit;
  moreLimits?: KeyLimit[];
  maxConcurrency?: number;
  noQueue?: boolean;
  spend?: { today: Spend; month: Spend; total: Spend };
  // its limits as used now, the first the one shown
  used?: KeyUse;
  usedAll?: KeyUse[];
  // what it may do beyond calling models: the subscription accounts it
  // is held to, the MCP servers it reaches, reading allowances, only
  // reading, the browser, the admin API, memory
  accounts?: string[];
  mcp?: string[];
  quotas?: boolean;
  readOnly?: boolean;
  browser?: boolean;
  admin?: string;
  memory?: boolean;
};

export type GatewayKeysState = { keys: GatewayKey[]; secret?: string };

// limitsOf is a key's limits in order, as its usedAll counts them
export const limitsOf = (k: GatewayKey): KeyLimit[] => [...(k.limit ? [k.limit] : []), ...(k.moreLimits ?? [])];

export const gatewayKeysKey = ["caller-keys"] as const;

export function getGatewayKeys(signal?: AbortSignal) {
  return get<GatewayKeysState>("caller-keys", undefined, signal);
}

type Action = "add-key" | "rename-key" | "rotate-key" | "on-key" | "off-key" | "remove-key" | "move-key" | "copy-key" | "limits-key" | "reset-limit-key" | "expires-key" | "concurrency-key";

// KeyChange is what a key action takes (access.Change): limits are the
// key's whole list for "limits-key" and the new key's for "add-key";
// expires its end, null for none; index the limit "reset-limit-key" resets
export type KeyChange = { key?: string; name?: string; index?: number; limits?: KeyLimit[]; expires?: string | null; maxConcurrency?: number; noQueue?: boolean };

// changeGatewayKey runs one of the key actions (access.Update); the answer
// is the keys as they now are, and the secret for add, rotate and copy.
export function changeGatewayKey(action: Action, change: KeyChange) {
  return post<GatewayKeysState>(`caller-keys/${action}`, change);
}
