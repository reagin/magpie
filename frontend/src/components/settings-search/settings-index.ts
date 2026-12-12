import type { SettingsState } from "@/api/settings.api";

// Every settings row, where it is and the words it is found by beside its
// name: each label is the one its SettingRow carries, which the search
// scrolls to; when says whether its page shows it now.
export type Found = { label: string; section: string; page: string; path: string; words?: string; when?: (s: SettingsState) => boolean };

const general = { page: "常规", path: "/settings" };
const models = { page: "模型", path: "/settings/models" };
const privacy = { page: "隐私", path: "/settings/privacy" };

export const settingsIndex: Found[] = [
  { ...general, section: "外观", label: "外观", words: "主题 深色 浅色 跟随系统 theme dark light" },
  { ...general, section: "外观", label: "强调色", words: "颜色 accent color" },
  { ...general, section: "网络", label: "代理", words: "proxy http socks" },
  { ...general, section: "用量与额度", label: "货币", words: "美元 人民币 currency usd cny" },
  { ...general, section: "用量与额度", label: "时区", words: "time zone timezone" },
  { ...general, section: "用量与额度", label: "每天起始时刻", words: "一天 day start" },
  { ...general, section: "用量与额度", label: "后台读取额度", words: "额度 刷新 quota" },
  { ...general, section: "请求记录", label: "对话记录保留", words: "天数 保留 keep days" },
  { ...general, section: "请求记录", label: "对话记录占用上限", words: "空间 磁盘 size" },
  { ...general, section: "请求记录", label: "显示请求内容", words: "正文 body content" },
  { ...general, section: "回复", label: "回复中的模型名", words: "model name" },
  { ...general, section: "回复", label: "简洁输出", words: "concise terse" },
  { ...general, section: "回复", label: "循环检测", words: "重复 loop" },
  { ...general, section: "预热与签到", label: "ChatGPT 额度预热", words: "codex warm up" },
  { ...general, section: "预热与签到", label: "Claude 额度预热", words: "warm up" },
  { ...general, section: "预热与签到", label: "WorkBuddy 每日签到", words: "check in", when: (s) => !!s.workbuddy },
  { ...general, section: "预热与签到", label: "Trae 每日签到", words: "check in", when: (s) => !!s.trae },
  { ...general, section: "预热与签到", label: "MiniMax 每日签到", words: "check in", when: (s) => !!s.minimax },
  { ...general, section: "预热与签到", label: "Qoder 每日签到", words: "check in", when: (s) => !!s.qoder },
  { ...general, section: "关于", label: "版本", words: "version" },
  { ...general, section: "关于", label: "网关地址", words: "gateway url 地址" },
  { ...models, section: "网页搜索", label: "搜索模型", words: "web search 联网" },
  { ...models, section: "网页搜索", label: "优先使用", words: "search api 搜索" },
  { ...models, section: "识图", label: "识图模型", words: "vision image 图片" },
  { ...models, section: "图片与视频", label: "生图模型", words: "image generation 画图" },
  { ...models, section: "图片与视频", label: "图片分辨率", words: "resolution size" },
  { ...models, section: "图片与视频", label: "视频模型", words: "video" },
  { ...models, section: "语音", label: "语音转文字", words: "transcription stt 听写" },
  { ...models, section: "语音", label: "文字转语音", words: "speech tts 朗读" },
  { ...privacy, section: "发送前脱敏", label: "密钥与凭证", words: "脱敏 masking redact secret key" },
  { ...privacy, section: "发送前脱敏", label: "保持密钥格式", words: "脱敏 shape" },
  { ...privacy, section: "发送前脱敏", label: "个人信息", words: "脱敏 邮箱 手机号 personal email phone" },
  { ...privacy, section: "自定义词", label: "词语", words: "脱敏 words" },
  { ...privacy, section: "自定义词", label: "不区分大小写", words: "case" },
  { ...privacy, section: "自定义词", label: "只匹配完整的词", words: "whole word" },
];

// findSettings is the rows shown now whose name, section, page or words
// hold every word typed, those named by it first
export function findSettings(query: string, st: SettingsState | undefined): Found[] {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return [];
  const hay = (f: Found) => `${f.label} ${f.section} ${f.page} ${f.words ?? ""}`.toLowerCase();
  const hits = settingsIndex.filter((f) => (!f.when || (st && f.when(st))) && words.every((w) => hay(f).includes(w)));
  const named = (f: Found) => words.every((w) => f.label.toLowerCase().includes(w));
  return [...hits.filter(named), ...hits.filter((f) => !named(f))];
}
