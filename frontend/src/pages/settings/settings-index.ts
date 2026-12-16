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
const observability = { section: "observability", page: "可观测性", group: "OTLP 导出" };
const usage = { section: "usage", page: "用量" };
const about = { section: "about", page: "关于", group: "magpie" };
const user = { section: "user", page: "用户" };

export const settingsIndex: Found[] = [
  { ...user, group: "账号", label: "头像", words: "avatar picture photo profile 照片 图片 账号" },
  { ...user, group: "账号", label: "用户名", words: "user name login 登录 账号 密码 password" },
  { ...user, group: "外观", label: "主题", words: "外观 深色 浅色 跟随系统 theme dark light appearance" },
  { ...user, group: "外观", label: "强调色", words: "外观 颜色 accent color" },
  { ...network, group: "出站连接", label: "代理", words: "proxy http socks" },
  { ...usage, group: "统计", label: "货币", words: "美元 人民币 currency usd cny" },
  { ...usage, group: "统计", label: "时区", words: "time zone timezone utc gmt" },
  { ...usage, group: "统计", label: "每天起始时刻", words: "一天 day start" },
  { ...quota, group: "读取", label: "读取额度", words: "额度 刷新 quota 查看" },
  { ...quota, group: "读取", label: "后台定时读取", words: "额度 刷新 间隔 quota", when: (s) => s.quotaReads !== "asked" },
  { ...usage, group: "请求记录", label: "对话记录保留", words: "天数 保留 keep days" },
  { ...usage, group: "请求记录", label: "对话记录占用上限", words: "空间 磁盘 size" },
  { ...usage, group: "请求记录", label: "显示请求内容", words: "正文 body content" },
  { ...models, group: "回复", label: "回复中的模型名", words: "model name" },
  { ...models, group: "回复", label: "简洁输出", words: "concise terse" },
  { ...models, group: "回复", label: "循环检测", words: "重复 loop" },
  { ...quota, group: "ChatGPT 额度预热", label: "ChatGPT 窗口重置后", words: "codex warm up 预热" },
  { ...quota, group: "ChatGPT 额度预热", label: "ChatGPT 每天定时开窗", words: "codex warm up 预热 时刻 时间" },
  { ...quota, group: "Claude 额度预热", label: "Claude 窗口重置后", words: "warm up 预热" },
  { ...quota, group: "Claude 额度预热", label: "Claude 每天定时开窗", words: "warm up 预热 时刻 时间" },
  { ...quota, group: "每日签到", label: "签到时间", words: "check in 时刻", when: (s) => !!(s.workbuddy || s.trae || s.minimax || s.qoder || s.checkinRelays?.length || s.checkinPlugins?.length) },
  { ...quota, group: "每日签到", label: "WorkBuddy 每日签到", words: "check in", when: (s) => !!s.workbuddy },
  { ...quota, group: "每日签到", label: "Trae 每日签到", words: "check in", when: (s) => !!s.trae },
  { ...quota, group: "每日签到", label: "MiniMax 每日签到", words: "check in", when: (s) => !!s.minimax },
  { ...quota, group: "每日签到", label: "Qoder 每日签到", words: "check in", when: (s) => !!s.qoder },
  { ...about, label: "版本", words: "version" },
  { ...about, label: "网关地址", words: "gateway url 地址" },
  { ...builtin, label: "网页搜索", words: "web search 联网 搜索模型 search api 优先使用" },
  { ...builtin, label: "识图", words: "vision image 图片 识图模型" },
  { ...builtin, label: "生图", words: "image generation 画图 生图模型 图片分辨率 resolution size" },
  { ...builtin, label: "视频生成", words: "video generation 视频 视频模型" },
  { ...builtin, label: "视频分析", words: "video vision analyze 看视频 视频理解 录屏" },
  { ...builtin, label: "语音工具的识别语言、声音与格式", words: "transcribe tts voice language format 语言 声音 音色 格式" },
  { ...models, group: "语音", label: "语音转文字", words: "transcription stt 听写" },
  { ...models, group: "语音", label: "文字转语音", words: "speech tts 朗读" },
  { ...privacy, group: "发送前脱敏", label: "密钥与凭证", words: "脱敏 masking redact secret key" },
  { ...privacy, group: "发送前脱敏", label: "保持密钥格式", words: "脱敏 shape" },
  { ...privacy, group: "发送前脱敏", label: "个人信息", words: "脱敏 邮箱 手机号 personal email phone" },
  { ...privacy, group: "自定义词", label: "词语", words: "脱敏 words" },
  { ...privacy, group: "自定义词", label: "不区分大小写", words: "case" },
  { ...privacy, group: "自定义词", label: "只匹配完整的词", words: "whole word" },
  { ...privacy, group: "本地模型", label: "用本地模型查找", words: "脱敏 模型 姓名 地址 阈值 置信度 下载 astrlink guard privacy filter pii model threshold" },
  { ...privacy, group: "发现敏感值时", label: "API 密钥", words: "脱敏 提醒 拦截 处理方式 warn block action", when: (s) => s.redact },
  { ...privacy, group: "例外与迁移", label: "从不脱敏", words: "脱敏 例外 白名单 allow" },
  { ...privacy, group: "例外与迁移", label: "全部脱敏设置", words: "脱敏 导入 导出 复制 import export" },
  { ...models, group: "路由", label: "备用模型", words: "fallback 回退 兜底" },
  { ...models, group: "路由", label: "被拒答后再问", words: "refusal 拒绝 重试 retry" },
  { ...models, group: "路由", label: "告诉客户端的最长等待", words: "retry-after 等待 限额 限流 rate limit" },
  { ...models, group: "路由", label: "意图判断超时", words: "路由组 classify timeout 意图" },
  { ...models, group: "路由", label: "停用的模型", words: "禁用 disable block 模型" },
  { ...models, group: "路由", label: "不带供应商的模型 ID", words: "bare model id 模型列表 models" },
  { ...observability, label: "导出链路", words: "otel otlp trace 链路 langfuse jaeger tempo" },
  { ...observability, label: "采集服务地址", words: "otel otlp endpoint collector" },
  { ...observability, label: "请求头", words: "otel otlp headers authorization" },
  { ...observability, label: "导出指标", words: "otel metrics 指标" },
  { ...observability, label: "链路内容", words: "otel body content 内容" },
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
