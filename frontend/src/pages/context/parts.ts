import type { CtxTag, PromptItem } from "@/api/context.api";
import { formatTokens } from "@/utils/format";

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

export const pct = (x: number) => `${Math.round(x * 100)}%`;

// how full a window is, by the share used
export function health(fill: number): { tone: "ok" | "warn" | "bad"; word: string } {
  return fill < 0.75 ? { tone: "ok", word: "健康" } : fill < 0.9 ? { tone: "warn", word: "渐满" } : { tone: "bad", word: "将满" };
}
export const toneText = { ok: "text-success", warn: "text-warning", bad: "text-destructive" } as const;

// an agent's score in words, and the tone it is drawn in
export function grade(score: number): { tone: "ok" | "warn" | "bad"; word: string } {
  return score >= 85 ? { tone: "ok", word: "优秀" } : score >= 70 ? { tone: "ok", word: "良好" } : score >= 50 ? { tone: "warn", word: "一般" } : { tone: "bad", word: "待改进" };
}

export const scoreName: Record<string, string> = { cache: "缓存", lean: "起步轻", pace: "增速", reliable: "可靠性" };
export const scoreNote: Record<string, string> = {
  cache: "服务商从缓存读取的提示词占比：90% 即满分",
  lean: "每个请求一开始就带着的内容（系统提示词、工具、记忆）占窗口的比例：不超过 5% 即满分",
  pace: "每个请求比上一个多出的量：不超过窗口的 1% 即满分",
  reliable: "未失败的请求：失败率达 20% 时为 0 分",
};

// what an agent's prompts tell of it: each tag's name, and its line on
// hover told by the number it carries
const tags: Record<string, [string, (v: number) => string]> = {
  "cache-friendly": ["缓存友好", (v) => `它的提示词有 ${pct(v)} 是服务商从缓存读取的`],
  "cache-misses": ["缓存常未命中", (v) => `只有 ${pct(v)} 的提示词来自缓存：每个请求都要为大部分提示词重新付费`],
  lean: ["起步轻", (v) => `每个请求一开始就带着 ${formatTokens(v)} 的系统提示词、工具和记忆`],
  "heavy-start": ["起步重", (v) => `你还没说一个字，每个请求就已带着 ${formatTokens(v)} 的系统提示词、工具和记忆`],
  "mcp-heavy": ["MCP 偏重", (v) => `MCP 服务器的工具定义在每个请求里占 ${formatTokens(v)}`],
  "tool-heavy": ["工具调用多", (v) => `工具结果占它提示词的 ${pct(v)}`],
  "file-reader": ["读文件多", (v) => `它读取的文件占提示词的 ${pct(v)}`],
  "memory-heavy": ["记忆偏重", (v) => `指令文件和记忆占它提示词的 ${pct(v)}`],
  "fills-fast": ["涨得快", (v) => `每个请求比上一个多 ${formatTokens(v)}（中位数）`],
  "near-full": ["常接近满", (v) => `有会话已用掉窗口额度的 ${pct(v)}`],
  compacts: ["会压缩", (v) => `它的上下文被压缩了 ${v} 次`],
  steady: ["稳定", () => "失败的请求不到 1%"],
  flaky: ["不稳定", (v) => `${pct(v)} 的请求失败了`],
};
export function tagOf(t: CtxTag): { name: string; note: string } {
  const def = tags[t.key];
  return def ? { name: def[0], note: def[1](t.value ?? 0) } : { name: t.key, note: t.key };
}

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
