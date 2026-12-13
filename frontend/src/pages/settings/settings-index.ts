import type { SettingsState } from "@/api/settings.api";

// Every settings row, the section of the settings dialog it is in and the
// words it is found by beside its name: each label is the one its
// SettingRow carries, which the search scrolls to; when says whether its
// section shows it now.
// href, where set, is the page the setting lives on outside the dialog.
export type Found = { label: string; section: string; page: string; group?: string; words?: string; href?: string; when?: (s: SettingsState) => boolean };

const models = { section: "models", page: "模型" };
// magpie's own tools, set up on the MCP page
const builtin = { section: "", page: "MCP", group: "内置工具", href: "/mcp" };
const privacy = { section: "privacy", page: "隐私" };
const quota = { section: "quota", page: "额度" };
const network = { section: "network", page: "网络" };
const usage = { section: "usage", page: "用量" };
const appearance = { section: "appearance", page: "外观" };
const about = { section: "about", page: "关于" };

export const settingsIndex: Found[] = [
  { ...appearance, label: "外观", words: "主题 深色 浅色 跟随系统 theme dark light" },
  { ...appearance, label: "强调色", words: "颜色 accent color" },
  { ...network, label: "代理", words: "proxy http socks" },
  { ...usage, label: "货币", words: "美元 人民币 currency usd cny" },
  { ...usage, label: "时区", words: "time zone timezone" },
  { ...usage, label: "每天起始时刻", words: "一天 day start" },
  { ...quota, label: "后台读取额度", words: "额度 刷新 quota" },
  { ...usage, group: "请求记录", label: "对话记录保留", words: "天数 保留 keep days" },
  { ...usage, group: "请求记录", label: "对话记录占用上限", words: "空间 磁盘 size" },
  { ...usage, group: "请求记录", label: "显示请求内容", words: "正文 body content" },
  { ...models, group: "回复", label: "回复中的模型名", words: "model name" },
  { ...models, group: "回复", label: "简洁输出", words: "concise terse" },
  { ...models, group: "回复", label: "循环检测", words: "重复 loop" },
  { ...quota, group: "预热与签到", label: "ChatGPT 额度预热", words: "codex warm up" },
  { ...quota, group: "预热与签到", label: "Claude 额度预热", words: "warm up" },
  { ...quota, group: "预热与签到", label: "WorkBuddy 每日签到", words: "check in", when: (s) => !!s.workbuddy },
  { ...quota, group: "预热与签到", label: "Trae 每日签到", words: "check in", when: (s) => !!s.trae },
  { ...quota, group: "预热与签到", label: "MiniMax 每日签到", words: "check in", when: (s) => !!s.minimax },
  { ...quota, group: "预热与签到", label: "Qoder 每日签到", words: "check in", when: (s) => !!s.qoder },
  { ...about, label: "版本", words: "version" },
  { ...about, label: "网关地址", words: "gateway url 地址" },
  { ...builtin, label: "网页搜索", words: "web search 联网 搜索模型 search api 优先使用" },
  { ...builtin, label: "识图", words: "vision image 图片 识图模型" },
  { ...builtin, label: "生图", words: "image generation 画图 生图模型 图片分辨率 resolution size" },
  { ...builtin, label: "视频", words: "video 视频模型" },
  { ...models, group: "语音", label: "语音转文字", words: "transcription stt 听写" },
  { ...models, group: "语音", label: "文字转语音", words: "speech tts 朗读" },
  { ...privacy, group: "发送前脱敏", label: "密钥与凭证", words: "脱敏 masking redact secret key" },
  { ...privacy, group: "发送前脱敏", label: "保持密钥格式", words: "脱敏 shape" },
  { ...privacy, group: "发送前脱敏", label: "个人信息", words: "脱敏 邮箱 手机号 personal email phone" },
  { ...privacy, group: "自定义词", label: "词语", words: "脱敏 words" },
  { ...privacy, group: "自定义词", label: "不区分大小写", words: "case" },
  { ...privacy, group: "自定义词", label: "只匹配完整的词", words: "whole word" },
];

// findSettings is the rows shown now whose name, group, section or words
// hold every word typed, those named by it first
export function findSettings(query: string, st: SettingsState | undefined): Found[] {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return [];
  const hay = (f: Found) => `${f.label} ${f.group ?? ""} ${f.page} ${f.words ?? ""}`.toLowerCase();
  const hits = settingsIndex.filter((f) => (!f.when || (st && f.when(st))) && words.every((w) => hay(f).includes(w)));
  const named = (f: Found) => words.every((w) => f.label.toLowerCase().includes(w));
  return [...hits.filter(named), ...hits.filter((f) => !named(f))];
}
