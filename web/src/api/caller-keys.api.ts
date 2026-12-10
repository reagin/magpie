import { get, post } from "./client";

export type Spend = { calls: number; tokens: number; cost: number; unpriced?: boolean };

export type GatewayKey = {
  id: string;
  name: string;
  off?: boolean;
  masked?: string;
  models?: string[];
  expires?: string;
  spend?: { today: Spend; month: Spend; total: Spend };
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
