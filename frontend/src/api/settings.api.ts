import { get, post } from "./client";
import type { ModelRef } from "./groups.api";

export type SearchKey = { ref: string; masked: string; off?: boolean; rest?: string };
export type SearchAPI = { vendor: string; name: string; url?: string; ready: boolean; off?: boolean; keyList: SearchKey[] };
export type SearchVendor = { id: string; name: string; keysURL?: string; needURL?: boolean; keyOptional?: boolean };
export type SearchChoice = { id: string; name: string; icon?: string; models: ModelRef[] };
export type RedactRule = { kind: string; prefix?: string; regex?: string };
// what is done with a value of a kind found other than masking it
export type MaskAction = "warn" | "block";
// OTel is the export of the gateway's traces to an OTLP/HTTP collector
export type OTel = { enabled?: boolean; endpoint?: string; headers?: Record<string, string>; metrics?: boolean; bodies?: boolean; bodiesWhole?: boolean };

// The settings as the page reads them (admin/api settingsJSON): the saved
// values, every secret left out, and the choices their rows offer.
export type SettingsState = {
  version: string;
  gateway: string;
  proxyNow: string;
  proxySource: string;

  currency: string;
  // totalCurrency is what a sum of several providers' costs is shown in
  // when the currency is each provider's own: usd or cny
  totalCurrency?: string;
  // fx is the yuan a dollar buys, as last read, and with the currency
  // "provider" the providers whose costs are in yuan
  fx: { rate: number; at?: string; stale: boolean; yuan?: string[] };
  dayStart: number;
  // the IANA zone the days are cut in, "" for the server's: systemZone,
  // its name, or its offset now where the system gives none
  timeZone: string;
  systemZone: string;
  proxy: string;
  gatewayKeepDays: number;
  gatewayKeepMB: number;
  // Show request content, off unless the admin turned it on
  showRequestText?: boolean;
  noUsageStats: boolean;
  quotaEvery: number;
  // when allowances are read: "" whenever magpie needs them, "asked" only
  // when the user looks (then never in the background)
  quotaReads?: string;
  codexWarmup: string;
  claudeWarmup: string;
  // the times of day a 5-hour window is started at, where none runs, each
  // "06:00" in the zone clockZones keeps for it; and when an account was
  // last warmed
  codexWarmAts?: string[];
  claudeWarmAts?: string[];
  codexWarmed?: string;
  claudeWarmed?: string;
  // the zone each setting's times of day were set in, by its key
  clockZones?: Record<string, string>;
  workbuddyCheckin: boolean;
  traeCheckin: boolean;
  minimaxCheckin: boolean;
  qoderCheckin: boolean;
  // the time of day every daily check-in waits for, "" as the day turns
  checkinAt?: string;
  // each check-in's accounts' last answers
  workbuddyCheckins?: Checkin[];
  traeCheckins?: Checkin[];
  minimaxCheckins?: Checkin[];
  qoderCheckins?: Checkin[];
  // the relays (New API sites) and plugins that check in, each on or off
  checkinRelays?: CheckinSite[];
  checkinPlugins?: CheckinSite[];
  replyModel: string;
  conciseOutput: boolean;
  noLoopGuard: boolean;
  groupSink: boolean;
  groupFirstToken: number;
  groupPatience: number;
  // where every provider's requests go once its own fallbacks can't take
  // them, models and routing groups in order
  fallback?: string[];
  // more askings of a request the vendor refused, unset for every one left
  refusalRetries?: number | null;
  // the longest wait an agent is told, in seconds; unset for the vendor's
  retryAfterCap?: number | null;
  keepHeldAfter?: number | null;
  // seconds a routing group's classifier is given, 0 for the default (15)
  classifyTimeout?: number;
  // models refused on every path through magpie, each an id or a glob
  disabledModels?: string[];
  // /v1/models lists each model by its own id too, or by it alone
  bareModelIDs?: boolean;
  bareModelIDsOnly?: boolean;
  otel?: OTel;

  redact: boolean;
  redactPersonal: boolean;
  redactShape: boolean;
  redactWords?: string[];
  redactWordsAnyCase: boolean;
  redactWordsWhole: boolean;
  redactRules?: RedactRule[];
  redactActions?: Record<string, MaskAction>;
  redactAllow?: string[];
  // every masking setting as one text, to import into another magpie
  maskingSet: string;

  vision: string;
  visionAuto?: string;
  visionModels: ModelRef[];
  // the reasoning level picked for it, the levels its model has, and the
  // one of them the pick comes to
  visionEffort?: string;
  visionEfforts?: string[];
  visionEffortNow?: string;
  imageGen: string;
  imageGenAuto?: string;
  imageGenModels: ModelRef[];
  imageResolution: string;
  // minutes, 0 for the default (5)
  imageTimeout?: number;
  videoGen: string;
  videoGenAuto?: string;
  videoGenModels: ModelRef[];
  // minutes a video's vendor is given each call, 0 for the default (5)
  videoTimeout?: number;
  speechToText: string;
  speechToTextAuto?: string;
  speechToTextModels: ModelRef[];
  textToSpeech: string;
  textToSpeechAuto?: string;
  textToSpeechModels: ModelRef[];
  // the defaults of magpie's speech tools: the language speech_to_text
  // names (ISO-639-1, "" for the model to tell), and the voice and format
  // text_to_speech reads in ("" for alloy and mp3)
  speechLanguage?: string;
  speechVoice?: string;
  speechFormat?: string;
  // the model analyze_video watches with, as vision is for images
  videoVision: string;
  videoVisionAuto?: string;
  videoVisionModels: ModelRef[];
  // its reasoning level, as visionEffort's
  videoVisionEffort?: string;
  videoVisionEfforts?: string[];
  videoVisionEffortNow?: string;
  // the allowance cards show what is left of each window (else what is
  // used), and leave out the parts named (pace, whole, cost, resets)
  quotaLeft?: boolean;
  cardHide?: string[];
  // the allowance cards' order by provider, the cards (tray card id and
  // kind) and the window rows (provider and row) the Overview leaves out,
  // and a provider's cards shown inside another's (from: to)
  usageOrder?: string[];
  usageCardsHidden?: string[];
  usageWindowsHidden?: string[];
  usageBound?: Record<string, string>;
  // the ChatGPT and Claude accounts signed in here, and each ChatGPT
  // account's say on its reset cards and its credits (lower case)
  codexUsers?: string[];
  claudeUsers?: string[];
  codexAutoReset?: string[];
  codexAutoResetOnly?: Record<string, string>;
  codexResetLead?: number;
  codexNoCredits?: string[];
  codexCreditsLast?: string[];
  codexCreditsFirst?: string[];
  // the built-in tools the MCP router lists, by the tool heading each row
  // of the MCP page (web_search, speech_to_text…): none until turned on
  builtinOn?: string[];

  searcher: string;
  searchAuto?: string;
  searcherEffort?: string;
  searchEfforts?: string[];
  searchEffortNow?: string;
  // "" for the search model first, "api" for the search APIs first
  searchFirst: string;
  // results a search names no count for, 0 for the default (6)
  searchCount?: number;
  searchAll?: boolean;
  searchFetch?: boolean;
  searchChoices: SearchChoice[];
  searchAPIs: SearchAPI[];
  searchVendors: SearchVendor[];
  workbuddy: boolean;
  trae: boolean;
  minimax: boolean;
  qoder: boolean;
};

// what came of an account's daily check-in
export type Checkin = {
  user?: string;
  name?: string;
  day: string;
  at: string;
  outcome: "claimed" | "done" | "ineligible" | "inactive" | "failed" | "captcha" | "own-app";
  credit?: number;
  msg?: string;
};

export type CheckinSite = { id: string; name: string; on: boolean; checkins?: Checkin[] };

export const settingsKey = ["settings"] as const;

export function getSettings(signal?: AbortSignal) {
  return get<SettingsState>("settings", undefined, signal);
}

// saveSettings saves the values changed, each replacing what was saved;
// times of day are read in this browser's zone
export function saveSettings(changed: Record<string, unknown>) {
  return post<SettingsState>("settings", { ...changed, clockZone: Intl.DateTimeFormat().resolvedOptions().timeZone });
}

// arrangeUsage saves the allowance cards' arrangement: their order, the
// cards and rows hidden, a provider's cards shown inside another's (to ""
// on their own again); what isn't sent stays as it is
export function arrangeUsage(change: { order?: string[]; cardsHidden?: string[]; windowsHidden?: string[]; bound?: { from: string; to: string } }) {
  return post<SettingsState>("usage/arrange", change);
}

// setCodexAutoReset turns a ChatGPT account's own use of its reset cards
// on or off: at both times, or at when alone (week, expiring)
export function setCodexAutoReset(user: string, on: boolean, when?: "week" | "expiring") {
  return post<SettingsState>("settings/codex-auto-reset", when ? { user, on, when } : { user, on });
}

// setCodexCredits has a ChatGPT account spend its credits once a window
// runs out (on), and with first or last when it does
export function setCodexCredits(user: string, on: boolean, mode?: { first?: boolean; last?: boolean }) {
  return post<SettingsState>("settings/codex-credits", { user, on, ...mode });
}

// setQuotaLeft has the allowance cards show what is left (on), or used
export function setQuotaLeft(on: boolean) {
  return post<SettingsState>("settings/quota-left", { on });
}

export function setQuotaEvery(every: number) {
  return post<SettingsState>("settings/quota-every", { every });
}

export function setQuotaReads(reads: "" | "asked") {
  return post<SettingsState>("settings/quota-reads", { reads });
}

// a relay's or a plugin's daily check-in on or off, by its provider
export function setSiteCheckin(kind: "relay" | "plugin", provider: string, on: boolean) {
  return post<SettingsState>(`settings/${kind}-checkin`, { provider, on });
}

export function setRedactRules(rules: RedactRule[]) {
  return post<SettingsState>("settings/redact-rules", { rules });
}

export function setRedactActions(actions: Record<string, MaskAction>) {
  return post<SettingsState>("settings/redact-actions", { actions });
}

export function setRedactAllow(allow: string[]) {
  return post<SettingsState>("settings/redact-allow", { allow });
}

// importMasking takes every masking setting from another magpie's text
export function importMasking(text: string) {
  return post<SettingsState>("masking/import", { text });
}

export function setDisabledModels(models: string[]) {
  return post<SettingsState>("settings/disabled-models", { models });
}

export function setBareIDs(on: boolean, only: boolean) {
  return post<SettingsState>("settings/bare-ids", { on, only });
}

export function changeSearchAPI(change: { vendor: string; key?: string; url?: string; remove?: boolean; on?: boolean }) {
  return post<SettingsState>("settings/search-api", change);
}

export function changeSearchKeys(change: { vendor: string; add?: string; ref?: string; remove?: boolean; on?: boolean }) {
  return post<SettingsState>("settings/search-keys", change);
}
