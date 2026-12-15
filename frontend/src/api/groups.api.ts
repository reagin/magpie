import { get, post } from "./client";

export type ModelRef = { id: string; name: string; provider: string; providerName: string; icon?: string };

export type MemberInfo = { id: string; ready: boolean; provider?: string; name?: string; icon?: string; model?: string; on: boolean; group?: string; providerOff?: boolean; offWhy?: string };

export type Group = {
  id: string;
  name: string;
  note?: string;
  members: string[];
  routing?: string;
  output?: number;
  auto?: boolean;
  hidden?: boolean;
  disabled?: boolean;
  // template: the template it was added from, whose models magpie picks
  // as they change until the user changes a pick
  template?: string;
  ready: boolean;
  memberInfo: MemberInfo[];
  ref: string;
};

export type GroupDefaults = { sink: boolean; firstToken: number; patience: number };

// Template is a group for a common need made of the user's own models
// (provider.Template): none of its members when it can't be made, need
// saying what is missing
export type Template = { kind: string; group: Group & { members: string[] }; need?: "" | "provider" | "providers" | "cheap" | "plan"; of?: string };

// Pool is a provider with several keys or accounts on, routing over them
export type Pool = { provider: string; name: string; icon?: string; kind: "account" | "key"; who: string[]; routing: string; affinity: string; sink?: boolean; protocol?: string };

export type GroupsState = {
  groups: Group[];
  models: ModelRef[];
  found: boolean;
  // ofOne: a model one provider alone serves is a found group too
  ofOne: boolean;
  // skip: the providers kept out of found groups; skippable: those that can be
  skip: string[];
  skippable: { id: string; name: string; icon?: string }[];
  templates: Template[];
  pools: Pool[];
  defaults: GroupDefaults;
  shared?: string;
};

export const groupsKey = ["groups"] as const;

export function getGroups(signal?: AbortSignal) {
  return get<GroupsState>("groups", undefined, signal);
}

export function arrangeGroups(order: string[]) {
  return post<GroupsState>("groups/arrange", { order });
}

// A group is saved whole: an edit sends the group as it was read with the
// fields changed, so what the form doesn't show is kept.
export type GroupDraft = Partial<Group> & { id: string; name: string; members: string[]; routing: string; from?: string };

export function saveGroup(g: GroupDraft) {
  return post<GroupsState>("groups/save", g);
}

export function setGroupsFound(on: boolean) {
  return post<GroupsState>("groups/found", { on });
}

export function setGroupDefaults(d: GroupDefaults) {
  return post<GroupsState>("groups/defaults", d);
}

export function deleteGroup(id: string) {
  return post<GroupsState>("groups/delete", { id });
}

export function setGroupsOfOne(on: boolean) {
  return post<GroupsState>("groups/ofone", { on });
}

export function setGroupsSkip(skip: string[]) {
  return post<GroupsState>("groups/skip", { skip });
}

// addTemplate saves template kind as a group under name
export function addTemplate(t: { kind: string; name: string }) {
  return post<GroupsState>("groups/template", t);
}

// copyGroup saves a copy of group id under name
export function copyGroup(g: { id: string; name: string }) {
  return post<GroupsState>("groups/copy", g);
}

// shareGroup answers the group as text another magpie can take, no key in it
export function shareGroup(id: string) {
  return post<GroupsState>("groups/share", { id });
}

// GroupSaving is what a group's calls cost beside what the same calls
// would have cost on its priciest member alone (member), at list prices
export type GroupSaving = { cost: number; alone: number; member: string; calls: number; unpriced?: number };

// getGroupSavings is each group's last seven days, by id
export function getGroupSavings(signal?: AbortSignal) {
  return get<Record<string, GroupSaving>>("groups/savings", undefined, signal);
}

// Saved is what every group saved over a period: in all, by group with
// its [cost, alone] a day, and by day
export type Saved = {
  period: string;
  cost: number;
  alone: number;
  calls: number;
  unpriced?: number;
  groups: (GroupSaving & { id: string; name: string; daily: [number, number][] })[];
  days: { day: string; cost: number; alone: number }[];
};

export function getSaved(period: "7d" | "30d" | "all", signal?: AbortSignal) {
  return get<Saved>("groups/saved", { period }, signal);
}

// GroupTokens is each group's tokens a day over the last two weeks
export type GroupTokens = { days: string[]; groups: Record<string, number[]> };

export function getGroupTokens(signal?: AbortSignal) {
  return get<GroupTokens>("usage/groups", undefined, signal);
}
