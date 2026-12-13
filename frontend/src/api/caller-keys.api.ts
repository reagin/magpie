import { get, post } from "./client";

export type Spend = { calls: number; tokens: number; cost: number; unpriced?: boolean };

// KeyUse is how much of one of a key's limits its period has used
// (budget.Status): the caps, what is left of them, and spent once out
export type KeyUse = { period: string; days?: number; hours?: number; reset: string; calls: number; tokens: number; cost: number; tokenLimit?: number; costLimit?: number; tokensLeft: number; costLeft: number; spent: boolean; models?: string[] };

export type GatewayKey = {
  id: string;
  name: string;
  off?: boolean;
  masked?: string;
  models?: string[];
  expires?: string;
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

export const gatewayKeysKey = ["caller-keys"] as const;

export function getGatewayKeys(signal?: AbortSignal) {
  return get<GatewayKeysState>("caller-keys", undefined, signal);
}

type Action = "add-key" | "rename-key" | "rotate-key" | "on-key" | "off-key" | "remove-key" | "move-key" | "copy-key";

// changeGatewayKey runs one of the key actions (access.Update); the answer
// is the keys as they now are, and the secret for add, rotate and copy.
export function changeGatewayKey(action: Action, change: { key?: string; name?: string; index?: number }) {
  return post<GatewayKeysState>(`caller-keys/${action}`, change);
}
