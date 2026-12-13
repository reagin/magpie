import type { CtxTag } from "@/api/context.api";
import { pct } from "@/components/prompt";
import { formatTokens } from "@/utils/format";

// an agent's score in words, and the tone it is drawn in
// fewest is the requests a score needs before it says much: under it the
// card shows the readings but grades nothing
export const fewest = 5;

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

