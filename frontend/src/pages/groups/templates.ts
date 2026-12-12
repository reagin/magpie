import type { ModelRef, Template } from "@/api/groups.api";

// each template's name and what it does (provider.TemplateNames)
const words: Record<string, [string, string]> = {
  smart: ["难题给强模型，简单的给便宜模型", "难的任务交给最强的模型，简单的任务和压缩交给便宜模型"],
  thrifty: ["便宜优先", "先用便宜模型；需要高推理或便宜模型都失败时，交给最强的模型"],
  steady: ["永不卡住", "每家供应商最强的模型依次互为后备：一家挂了，Agent 照样能用"],
  plan: ["计划优先", "订阅和 Token 套餐优先，按量付费的密钥排在后面"],
  fast: ["最快优先", "最近响应最快的供应商排在最前"],
  even: ["均匀分担", "最强模型，在所有提供它的供应商和账号间轮流使用"],
};

export const tplName = (t: Template) => words[t.kind]?.[0] ?? t.group.name;
export const tplNote = (t: Template) => words[t.kind]?.[1] ?? "";

// tplNeed is what a template that can't be made is missing (provider.Need*)
export function tplNeed(t: Template): string {
  if (t.need === "providers") return `需要两家供应商的模型：目前只有 ${t.of ?? ""}`;
  if (t.need === "cheap") return `需要一个比 ${t.of ?? ""} 便宜的模型`;
  if (t.need === "plan") return "需要一个订阅或 Token 套餐";
  return t.need ? "请先添加供应商" : "";
}

// tplMembers names a template's members in the order they are tried
export function tplMembers(t: Template, models: ModelRef[]): string {
  const byID = new Map(models.map((m) => [m.id, m]));
  return t.group.members.map((id) => byID.get(id)?.name || id.slice(id.indexOf("/") + 1)).join(" → ");
}

// tplIcons are the logos of a template's members' providers, each once
export function tplIcons(t: Template, models: ModelRef[]): string[] {
  const byID = new Map(models.map((m) => [m.id, m]));
  return [...new Set(t.group.members.map((id) => byID.get(id)?.icon).filter((i): i is string => !!i))];
}
