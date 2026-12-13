import { get, post } from "./client";
import type { ModelRef } from "./groups.api";

export type SearchKey = { ref: string; masked: string; off?: boolean; rest?: string };
export type SearchAPI = { vendor: string; name: string; url?: string; ready: boolean; off?: boolean; keyList: SearchKey[] };
export type SearchVendor = { id: string; name: string; keysURL?: string; needURL?: boolean; keyOptional?: boolean };
export type SearchChoice = { id: string; name: string; icon?: string; models: ModelRef[] };
export type RedactRule = { kind: string; prefix?: string; regex?: string };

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
  timeZone: string;
  proxy: string;
  gatewayKeepDays: number;
  gatewayKeepMB: number;
  hideRequestText: boolean;
  noUsageStats: boolean;
  quotaEvery: number;
  codexWarmup: string;
  claudeWarmup: string;
  workbuddyCheckin: boolean;
  traeCheckin: boolean;
  minimaxCheckin: boolean;
  qoderCheckin: boolean;
  replyModel: string;
  conciseOutput: boolean;
  noLoopGuard: boolean;
  groupSink: boolean;
  groupFirstToken: number;
  groupPatience: number;
  fallback?: string[];

  redact: boolean;
  redactPersonal: boolean;
  redactShape: boolean;
  redactWords?: string[];
  redactWordsAnyCase: boolean;
  redactWordsWhole: boolean;
  redactRules?: RedactRule[];

  vision: string;
  visionAuto?: string;
  visionModels: ModelRef[];
  imageGen: string;
  imageGenAuto?: string;
  imageGenModels: ModelRef[];
  imageResolution: string;
  videoGen: string;
  videoGenAuto?: string;
  videoGenModels: ModelRef[];
  speechToText: string;
  speechToTextAuto?: string;
  speechToTextModels: ModelRef[];
  textToSpeech: string;
  textToSpeechAuto?: string;
  textToSpeechModels: ModelRef[];

  searcher: string;
  searchAuto?: string;
  searchFirst: string;
  searchChoices: SearchChoice[];
  searchAPIs: SearchAPI[];
  searchVendors: SearchVendor[];
  workbuddy: boolean;
  trae: boolean;
  minimax: boolean;
  qoder: boolean;
};

export const settingsKey = ["settings"] as const;

export function getSettings(signal?: AbortSignal) {
  return get<SettingsState>("settings", undefined, signal);
}

// saveSettings saves the values changed, each replacing what was saved;
// times of day are read in this browser's zone
export function saveSettings(changed: Record<string, unknown>) {
  return post<SettingsState>("settings", { ...changed, clockZone: Intl.DateTimeFormat().resolvedOptions().timeZone });
}

export function setQuotaEvery(every: number) {
  return post<SettingsState>("settings/quota-every", { every });
}

export function setRedactRules(rules: RedactRule[]) {
  return post<SettingsState>("settings/redact-rules", { rules });
}

export function changeSearchAPI(change: { vendor: string; key?: string; url?: string; remove?: boolean; on?: boolean }) {
  return post<SettingsState>("settings/search-api", change);
}

export function changeSearchKeys(change: { vendor: string; add?: string; ref?: string; remove?: boolean; on?: boolean }) {
  return post<SettingsState>("settings/search-keys", change);
}
