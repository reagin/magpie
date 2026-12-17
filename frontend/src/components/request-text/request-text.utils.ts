import type { PromptPiece } from "@/api/context.api";
import type { Call } from "@/api/trace.api";
import { formatMs } from "@/utils/format";
import { jsonOf } from "./body";

// what a request's text being out of reach means, by the server's word
export const gone: Record<string, string> = {
  hidden: "网关不保留请求内容",
  off: "网关已不再保留这个请求，也没有存档",
  missing: "这个请求的存档已不在",
  cut: "存档只保留了请求的开头，读不出这一部分",
  unread: "读不出这个请求的提示词",
};

export const roleName: Record<string, string> = {
  system: "系统",
  user: "用户",
  assistant: "助手",
  thinking: "思考",
  call: "调用",
  result: "结果",
  tool: "工具",
  image: "图片",
  sealed: "已加密",
};

// a text as it reads best: JSON indented, anything else as it came
export const pretty = (t: string) => jsonOf(t) ?? t;

// the pieces' text, for the clipboard
export const piecesText = (pieces: PromptPiece[]) => pieces.map((p) => (p.text ? pretty(p.text) : "")).filter(Boolean).join("\n\n");

const lines = (h: Record<string, string[]> | undefined) => Object.entries(h ?? {}).map(([k, v]) => `${k}: ${v.join(", ")}`).join("\n");

// the headers both ways as text, for the clipboard: the agent's request
// and what it was answered with, then each request magpie sent on and
// what came back (Headers shows them)
export function headersText(c: Call): string {
  const out: string[] = [];
  if (c.headers?.request) out.push(`# Agent → magpie\n${lines(c.headers.request)}`);
  if (c.headers?.response) out.push(`# magpie → Agent\n${lines(c.headers.response)}`);
  c.headers?.upstream?.forEach((u, i) => {
    out.push(`# 第 ${i + 1} 次尝试 · ${u.method} ${u.url}${u.status ? ` · ${u.status}` : ""}${u.ms ? ` · ${formatMs(u.ms)}` : ""}${u.proto ? ` · ${u.proto}` : ""}\n${lines(u.request)}`);
    if (u.response) out.push(`# 回复头\n${lines(u.response)}`);
  });
  return out.join("\n\n");
}
