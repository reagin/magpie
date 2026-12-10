import { get, post } from "./client";

export type ProviderModel = { id: string; name: string; on: boolean; free?: boolean; context?: number };
export type ProviderKeyInfo = { id: string; name?: string; masked: string; active: boolean; on: boolean; offUntil?: string };
export type Login = { agent: string; user: string; plan?: string; active: boolean; on: boolean; lapsed?: boolean; offUntil?: string };
export type ProviderAccount = { agent: string; agentName: string; agentIcon: string; user?: string; plan?: string; logins?: Login[] };

export type Provider = {
  id: string;
  name: string;
  icon: string;
  preset: string;
  host: string;
  chat: string;
  responses: string;
  anthropic: string;
  gemini?: string;
  website: string;
  keysUrl: string;
  key: { set: boolean; masked: string; optional: boolean };
  ready: boolean;
  off: boolean;
  models: ProviderModel[];
  exposed: number;
  keyList: ProviderKeyInfo[];
  account?: ProviderAccount;
  fetched?: string;
  listError?: string;
};

export type PresetKind = "vendor" | "relay" | "local" | "remote";

export type Preset = {
  id: string;
  name: string;
  icon: string;
  kind: PresetKind;
  website?: string;
  keysUrl?: string;
  noKey?: boolean;
  keyHint?: string;
  short?: string;
  added: boolean;
  endpointNeeded?: boolean;
  endpointHint?: string;
};

export type ProvidersState = { providers: Provider[]; presets: Preset[] };

export const providersKey = ["providers"] as const;

export function getProviders(signal?: AbortSignal) {
  return get<ProvidersState>("providers", undefined, signal);
}

export function arrangeProviders(order: string[]) {
  return post<ProvidersState>("providers/arrange", { order });
}

export function setProviderOn(id: string, on: boolean) {
  return post<ProvidersState>(`provider/${on ? "on" : "off"}`, { id });
}

export function deleteProvider(id: string) {
  return post<ProvidersState>("provider/delete", { id });
}

export type NewProvider = {
  preset?: string;
  name?: string;
  key?: string;
  // a custom provider's base URLs, by the API they speak
  chat?: string;
  anthropic?: string;
  responses?: string;
};

export function addProvider(p: NewProvider) {
  return post<ProvidersState>("provider/save", { ...p, new: true });
}

export function addProviderKey(id: string, key: string, name = "") {
  return post<ProvidersState>("keys/add", { id, key, name });
}

export function setProviderKey(action: "remove" | "on" | "off" | "use", id: string, ref: string) {
  return post<ProvidersState>(`keys/${action}`, { id, ref });
}

// Subscriptions: magpie follows the vendor's sign-in until the account is in.
export type SignIn = {
  id: string;
  agent: string;
  url: string;
  code?: string;
  state: "installing" | "waiting" | "done" | "failed" | "canceled";
  pasteCallback?: boolean;
  pasteCode?: boolean;
  instructions?: string;
  installing?: string;
  user?: string;
  error?: string;
};

export function startSignIn(agent: string, site?: string) {
  return post<SignIn>("signin", { agent, site, linkOnly: true });
}

export function getSignIn(id: string) {
  return get<SignIn>(`signin/${encodeURIComponent(id)}`);
}

export function cancelSignIn(id: string) {
  return post<void>(`signin/${encodeURIComponent(id)}/cancel`);
}

export function finishSignIn(id: string, url: string) {
  return post<SignIn>(`signin/${encodeURIComponent(id)}/callback`, { url });
}
