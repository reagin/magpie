import { get, post } from "./client";

// ModelStatus is a local masking model as it stands on this machine
// (pii.Status): downloaded or not, a download under way or its error,
// and where it runs once loaded.
export type ModelStatus = {
  model: string;
  name?: string;
  supported: boolean;
  installed: boolean;
  size: number;
  downloading?: boolean;
  done?: number;
  total?: number;
  error?: string;
  running?: boolean;
  device?: string;
  via?: string;
  failed?: string;
  loading?: boolean;
};

// PrivacyModel is Settings › Privacy's local model (admin/api
// privacyModelJSON): whether masking asks it, the model it uses (or
// would) with its status, the threshold, the folder the models are kept
// in, and every model there is to pick.
export type PrivacyModel = ModelStatus & {
  on: boolean;
  chosen?: boolean;
  folder: string;
  minScore: number;
  defaultScore: number;
  models: ModelStatus[];
};

export type PrivacyModelChange =
  | { do: "on" | "off" | "cancel" | "remove" }
  | { do: "pick"; model: string }
  // score 0 is the model's own
  | { do: "score"; score: number };

export const privacyModelKey = ["privacy-model"] as const;

export function getPrivacyModel(signal?: AbortSignal) {
  return get<PrivacyModel>("privacy-model", undefined, signal);
}

export function changePrivacyModel(change: PrivacyModelChange) {
  return post<PrivacyModel>("privacy-model", change);
}

const names: Record<string, string> = { "astrlink-guard": "AstrLink Guard", "privacy-filter": "Privacy Filter" };
export const modelName = (m: ModelStatus) => m.name || names[m.model] || m.model;
