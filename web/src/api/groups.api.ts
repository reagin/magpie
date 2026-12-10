import { get, post } from "./client";

export type ModelRef = { id: string; name: string; provider: string; providerName: string; icon?: string };

export type MemberInfo = { id: string; ready: boolean; provider?: string; name?: string; icon?: string; model?: string; on: boolean; group?: string; providerOff?: boolean; offWhy?: string };

export type Group = {
  id: string;
  name: string;
  note?: string;
  members: string[];
  routing?: string;
  auto?: boolean;
  hidden?: boolean;
  disabled?: boolean;
  ready: boolean;
  memberInfo: MemberInfo[];
  ref: string;
};

export type GroupDefaults = { sink: boolean; firstToken: number; patience: number };

export type GroupsState = { groups: Group[]; models: ModelRef[]; found: boolean; defaults: GroupDefaults };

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

// how a group spreads its requests over its members (provider.Routing)
export const routings = [
  { value: "order", label: "按顺序", hint: "依次尝试，前一个不可用时换下一个" },
  { value: "rotate", label: "轮流", hint: "成员之间轮流分配" },
  { value: "usage", label: "用量最少", hint: "交给用量最少的成员" },
  { value: "pace", label: "均衡额度", hint: "按各订阅额度的消耗速度分配" },
  { value: "weight", label: "按权重", hint: "按成员的权重分配" },
  { value: "free", label: "免费优先", hint: "先用免费的成员" },
  { value: "fast", label: "最快", hint: "交给最近响应最快的成员" },
  { value: "cheap", label: "最便宜", hint: "交给单价最低的成员" },
  { value: "drain", label: "先用完", hint: "先用完快到期的额度" },
] as const;
