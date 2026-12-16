import { get, post } from "./client";

// kind: what the user said the model makes, "" for what its vendor's list says
export type ModelKind = "" | "image" | "video" | "speech" | "transcription";
// efforts: the reasoning levels it has; kept: those agents are offered,
// given: only the levels it was given are known; reasonless: it is sent
// no reasoning field. context is what a prompt may hold, what agents are
// told; whole the window prompt and reply share, when larger (GPT-5.4 on)
export type ProviderModel = {
  id: string;
  name: string;
  on: boolean;
  free?: boolean;
  context?: number;
  whole?: number;
  output?: number;
  kind?: ModelKind;
  efforts?: string[];
  kept?: string[];
  given?: boolean;
  reasonless?: boolean;
  images?: boolean;
  inputs?: string[];
};
// KeyRest is a key's or account's rest after a failure: why, the status
// that said so, and until when (provider.KeyRest)
export type KeyRest = { why: string; status: number; until: string; key?: string; model?: string };
export type ProviderKeyInfo = { id: string; name?: string; masked: string; active: boolean; on: boolean; offUntil?: string; rest?: KeyRest; rests?: KeyRest[]; usageCap?: boolean };
// Budget is what a provider of keys may spend in a period, what the
// gateway counted spent of it, and when it renews; held once spent
export type Budget = { usd: number; period: string; spent: number; reset: string; held?: boolean; unknown?: boolean };
// Login is a subscription's account as magpie keeps it (provider.Login)
export type Login = {
  agent: string;
  user: string;
  plan?: string;
  // the agent is signed in to it now
  active: boolean;
  // used: the active one, or next in line
  on: boolean;
  // why it can't be used until it is signed in again
  lapsed?: string;
  // the active one, set aside while the others are used
  paused?: boolean;
  // off until then, back on by itself
  offUntil?: string;
  // the plan's end
  until?: string;
  // the agent's own sign-in, not one magpie added
  own?: boolean;
  // set aside while spent, back once it has room
  returns?: boolean;
  // a Claude setup-token, and whether Claude Code itself uses it
  token?: boolean;
  uses?: boolean;
  // a Codex access token alone, never renewed
  accessOnly?: boolean;
};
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
  // its image models, offered apart from the chat ones
  drawIds?: string[];
  // how it bills as taken: plan, payg or mixed
  billingKind?: string;
  // what it bills at now against its list price, 0 for 1×
  rateNow?: number;
  budgets?: Budget[];
  // a saved proxy it chooses that this computer does not have
  proxyGone?: string;
  // its accounts' rests in force, by user
  accountRests?: Record<string, KeyRest[]>;
  accountCaps?: Record<string, number>;
  accountWindowCaps?: Record<string, Record<string, number>>;
  accountWindowAmounts?: Record<string, Record<string, number>>;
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
  endpointNeeded?: string;
  endpointHint?: string;
  // a vendor at the user's own resource (Azure): its address is typed, as this placeholder shows
  endpoint?: string;
  chat?: string;
  responses?: string;
  anthropic?: string;
  gemini?: string;
  decide?: string;
  note?: string;
  // the ways in a vendor offers (plans, regions), the first its own
  regions?: PresetRegion[];
  regionLabel?: string;
  splitAccounts?: boolean;
  // Zhipu's team plans take an organisation and a project
  zhipuTeam?: boolean;
};

export type PresetRegion = { id: string; name: string; chat?: string; responses?: string; anthropic?: string; catalog?: string; keysUrl?: string; website?: string };

// GatewayGroup is a routing group as the gateway lists it to agents
export type GatewayGroup = {
  id: string;
  name?: string;
  icons?: string[];
  providers?: string[];
  efforts?: string[];
  images?: boolean;
  inputs?: string[];
  context?: number;
  output?: number;
  members?: string[];
};

// GatewayState is where the gateway answers and the routing groups it
// lists. url is loopback on the machine it runs on; lan (always, as it
// listens on the network in Docker) adds where else clients reach it:
// lanURLs, MAGPIE_PUBLIC_URL among them as publicURL, those of them on
// the internet (lanPublic), and the host's address other containers use
// (containerHost); container says lanURLs are the container's own, which
// other machines can't reach
export type GatewayState = {
  url: string;
  running: boolean;
  models: number;
  groups?: GatewayGroup[];
  lan?: boolean;
  lanURLs?: string[];
  publicURL?: string;
  lanPublic?: string[];
  container?: boolean;
  containerHost?: string;
};

// Decider is a decision model System One asks (a Jev, a Clef), as the
// gateway serves it: provider/model
export type Decider = { id: string; name: string; provider: string; providerName: string; icon?: string };

export type ProvidersState = {
  providers: Provider[];
  gateway?: GatewayState;
  deciders?: Decider[];
  presets: Preset[];
  // built-in subscriptions that now run on a plugin, and those magpie gives nobody new
  movable?: string[];
  noNew?: string[];
  onPlugins?: string[];
  // what became of the vendor's side of the account a forget signed out
  signedOut?: Revocation;
};

// Revocation is what became of a signed-out account's sign-in at its
// vendor: ended there, no vendor asked (local), not asked (skipped), or
// asked without its saying the sign-in ended (failed); reason says why
export type Revocation = { state: "revoked" | "local" | "skipped" | "failed"; reason?: string };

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

// deleteProviders removes several at once; those that couldn't be are
// named in unremoved, with why
export function deleteProviders(ids: string[]) {
  return post<ProvidersState & { unremoved?: { id: string; error: string }[] }>("providers/delete", { ids });
}

// QuotaWindow is one allowance an account has, as its vendor reports it
// aside: a window shown beside the account's own (a pool's), not its allowance
export type QuotaWindow = { name: string; used: number; unlimited?: boolean; startsAt?: string; resetsAt?: string; notReadSince?: string; display?: string; text?: boolean; aside?: boolean };
// SubscriptionQuota is an account's reading: its windows, plan and end, or why there is none
export type SubscriptionQuota = { windows: QuotaWindow[]; plan?: string; user?: string; until?: string; error?: string; balance?: string };

// getLoginUsage reads each of an agent's accounts' allowance, by account
export function getLoginUsage(agent: string, signal?: AbortSignal) {
  return get<Record<string, SubscriptionQuota>>("login/usage", { agent }, signal);
}

// loginAction changes one of an agent's accounts: switch signs the agent in
// to it, on and off tick it (off for hours, 0 until turned on again),
// forget removes it from magpie
export function loginAction(action: "switch" | "forget" | "on" | "off", agent: string, user: string, hours = 0) {
  return post<ProvidersState>(`login/${action}`, { agent, user, hours });
}

// providerAction is one of a provider's own settings changed at once:
// its accounts' order (arrange), whether the agent stays signed in to one
// (keeplogin) or moves on by itself (autoswitch), how it routes over its
// keys or accounts (route), how long a conversation stays on one
// (affinity), and where one rate limited goes (sink)
export function providerAction(action: "arrange" | "keeplogin" | "autoswitch" | "route" | "affinity" | "sink" | "accountcap" | "windowcap", body: Record<string, unknown>) {
  return post<ProvidersState>(`provider/${action}`, body);
}

// Subscriptions: magpie follows the vendor's sign-in until the account is in.
export type SignIn = {
  id: string;
  agent: string;
  url: string;
  code?: string;
  state: "installing" | "waiting" | "done" | "failed" | "canceled";
  // what finishes it besides the browser: the address it ends on, the code its page shows, or a key
  pasteCallback?: boolean;
  pasteCode?: boolean;
  pasteKey?: boolean;
  keysURL?: string;
  // the port the browser is sent back to couldn't be opened: "reserved" or "busy"
  callbackBlocked?: string;
  callbackPort?: number;
  instructions?: string;
  // a page the agent's own CLI opened already
  opened?: boolean;
  installing?: string;
  user?: string;
  plan?: string;
  using?: boolean;
  // an account listed already, its sign-in renewed
  again?: boolean;
  error?: string;
  // failed after the vendor's page was done: trading its code for the account didn't work
  afterPage?: boolean;
};

// startSignIn begins a sign-in; magpie never opens its page itself, the
// browser that asked does. site: a way in (ChatGPT's "device"); user: the
// account signed in to again.
export function startSignIn(agent: string, o: { site?: string; user?: string } = {}) {
  return post<SignIn>("signin", { agent, ...o, linkOnly: true });
}

export function getSignIn(id: string) {
  return get<SignIn>(`signin/${encodeURIComponent(id)}`);
}

export function cancelSignIn(id: string) {
  return post<void>(`signin/${encodeURIComponent(id)}/cancel`);
}

// finishSignIn hands magpie what the browser ended on: the address, the code or a key
export function finishSignIn(id: string, url: string) {
  return post<void>(`signin/${encodeURIComponent(id)}/callback`, { url });
}

// addClaudeToken adds a Claude account by the token `claude setup-token` prints
export function addClaudeToken(token: string) {
  return post<{ user: string }>("signin/claude-token", { token });
}

// getSettledProviders is the list once a new account's models are in
export function getSettledProviders() {
  return get<ProvidersState>("providers", { wait: 1 });
}
