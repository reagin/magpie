import type { PromptItem } from "@/api/context.api";
import { formatPct } from "@/utils/format";

// the parts a prompt is read into (gateway.Part*), in the order they are
// drawn; upstream is what the vendor counted beyond what the agent sent
export const parts = ["system", "tools", "skills", "memory", "files", "results", "chat", "upstream"] as const;

export const partName: Record<string, string> = {
  system: "系统提示词",
  tools: "工具",
  skills: "技能",
  memory: "记忆",
  files: "文件",
  results: "工具结果",
  chat: "会话内容",
  upstream: "上游添加",
};

export const partNote: Record<string, string> = {
  system: "agent 自带的指令",
  tools: "它可调用的工具的定义",
  skills: "它可加载的技能：每个的名字和用途",
  memory: "指令文件、记忆和提醒",
  files: "它读取的文件和图片",
  results: "它调用的其他工具返回的内容",
  chat: "你和模型的对话，逐轮",
  upstream: "服务商计入、但不是你的 agent 发出的：供应商、插件或 magpie 在途中添加",
};

// each part's colour, from the chart tokens; what the vendor added is the
// text colour faded, the window's free room fainter still
export const partColor: Record<string, string> = {
  system: "bg-chart-6",
  tools: "bg-chart-2",
  skills: "bg-chart-7",
  memory: "bg-chart-4",
  files: "bg-chart-3",
  results: "bg-chart-5",
  chat: "bg-chart-1",
  upstream: "bg-foreground/35",
};
export const freeColor = "bg-foreground/[.07]";

// a share, as every page writes one (formatPct)
export const pct = formatPct;

// how full a window is, by the share used
export function health(fill: number): { tone: "ok" | "warn" | "bad"; word: string } {
  return fill < 0.75 ? { tone: "ok", word: "健康" } : fill < 0.9 ? { tone: "warn", word: "渐满" } : { tone: "bad", word: "将满" };
}
export const toneText = { ok: "text-success", warn: "text-warning", bad: "text-destructive" } as const;

// what an item of a prompt is called: a file's path or a tool's name as
// it is, magpie's own names for the rest
const itemNames: Record<string, string> = {
  prompt: "agent 提示词",
  harness: "harness 消息",
  billing: "计费头",
  environment: "环境信息",
  context: "上下文",
  skills: "技能",
  reminders: "系统提醒",
  compacted: "压缩后的摘要",
  image: "图片",
  document: "文档",
};
export function itemName(it: PromptItem): string {
  if (it.tag === "turn") return `第 ${it.name} 轮`;
  if (it.tag === "turns") return `更早的 ${it.n} 轮`;
  if (it.tag === "more") return `另外 ${it.n} 项`;
  return itemNames[it.name] ?? it.name;
}
