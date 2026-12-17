import type { TraceRoute, Try, Weighed } from "@/api/trace.api";
import type { TimePart } from "@/components/time-bar";
import { routings } from "@/constants/routings";
import { formatMs, formatPct, formatTokens } from "@/utils/format";

// What the Routing page says of a request in words: who routing put
// first and why, what each try answered, and where its time went.

// the gateway's failure kinds (gateway's fail*), as a try's status says them
const failWords: Record<string, string> = {
  rate: "限流",
  credit: "余额不足",
  quota: "额度用尽",
  other: "失败",
  auth: "需要重新登录",
  canceled: "已取消",
  refused: "被安全过滤拒绝",
  shape: "请求格式不被接受",
  sight: "不接受图片",
  toolimages: "不接受工具结果里的图片",
  proxy: "代理连不上",
  unreached: "主机无回应",
  offline: "没有网络",
  overloaded: "服务器过载",
  effort: "套餐不支持该推理强度",
  overflow: "超出该模型上下文",
  slow: "迟迟未开始",
  prompt: "Agent 的提示词被拒",
  restricted: "账号被服务商限制",
  suspended: "被服务商停用",
  verify: "账号需验证",
};

export const failWord = (fail?: string, rest?: Try["rest"]) =>
  fail === "quota" && rest?.why === "rate" ? failWords.rate : failWords[fail ?? ""] ?? "失败";

export const tryOk = (t: Try) => (t.status ?? 0) < 400 && !t.fail;

// the agent that asked, by the name people know it by: the client, never
// the gateway key it came with, which is said beside it (keyOf)
export const agentOf = (r: TraceRoute) => r.clientName || (r.agent && r.agent !== "other" ? r.agentName || r.agent : "你的 Agent");

// ownOf is the account or key one the gateway weighed is, by its name,
// "" for a provider asked as a whole
export function ownOf(w: Weighed): string {
  const own = w.kind === "provider" ? "" : w.who || w.user || "";
  return own !== w.name ? own : "";
}

// who names one the gateway weighed: a provider by its name, an account
// or a key after its provider's
export function who(w: Weighed): string {
  const own = ownOf(w);
  return own ? `${w.name} · ${own}` : w.name;
}

// seatOf is the one a try went to
export const seatOf = (r: TraceRoute, t: Try) => r.order.find((w) => w.id === t.id && (!t.model || w.model === t.model)) ?? r.order.find((w) => w.id === t.id);

const tryWho = (r: TraceRoute, t: Try) => {
  const w = seatOf(r, t);
  return w ? who(w) : t.id;
};

// the request's own state, as its row and the stage's mark show it
export type RouteState = "wait" | "ok" | "bad" | "off";
export function stateOf(r: TraceRoute): RouteState {
  if (!r.done) return "wait";
  if (r.canceled || r.status === 499) return "off";
  return r.error || (r.status ?? 0) >= 400 ? "bad" : "ok";
}

// headOf is what the stage's head says: whom the request was routed
// among, the group's or the provider's id it names, and how many were
// on; mode is the routing that picked, none when there was only one to
// pick
export function headOf(r: TraceRoute) {
  const g = r.group;
  const main = r.order.find((w) => !w.fallback) ?? r.order[0];
  const on = g?.members?.length || r.order.filter((w) => !w.fallback).length;
  const lone = !g && on <= 1;
  const routing = g ? g.routing : main?.routing ?? "";
  const mode = routings.find((m) => m.id === routing) ?? routings[0];
  const name = g ? g.name : main?.name || r.provider;
  const tail = (g ? " · 路由组" : "") + (r.order.length || g ? ` · 启用 ${on} 个` : "");
  return { name, group: g?.id, provider: g ? undefined : main?.provider || r.provider, tail, mode: lone ? "" : mode.name };
}

function noneWhy(r: TraceRoute) {
  if (!r.done) return "magpie 还没开始路由这个请求，所以还没选出由谁处理。";
  if (r.error) return `没有谁处理这个请求：${r.error}`;
  return `没有谁能处理 ${r.model}。`;
}

const hm = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });
const pct = (n: number) => `${Math.round(n)}%`;
const usd = (n: number) => `$${n < 1 ? n.toFixed(2) : Number(n.toFixed(2))}`;

// seatFacts is what the routing weighed one by, in a few words: how much
// of its allowance is used or its balance, what it can spend a hour,
// how fast it answered lately, the tokens it served, its price or that
// it is free
export function seatFacts(w: Weighed): string {
  const out: string[] = [];
  if (w.balance !== undefined) out.push(`余额 ${w.balance.toFixed(2)}${w.unit ? ` ${w.unit}` : ""}`);
  else if (w.known && w.used !== undefined) out.push(`已用 ${pct(w.used)}`);
  if (w.pace) out.push(`每小时可用 ${w.pace.toFixed(1)}%`);
  if (w.lateTtft) out.push(`首字 ${formatMs(w.lateTtft)}`);
  if (w.lateTps) out.push(`${Math.round(w.lateTps)} tok/s`);
  if (w.tokens) out.push(`近期 ${formatTokens(w.tokens)} token`);
  if (w.free) out.push("免费");
  else if (w.price) out.push(`${usd(w.price.input)} / ${usd(w.price.output)} 每百万${w.price.peak ? " · 高峰价" : ""}`);
  if (w.expires) out.push(`${hm.format(new Date(w.expires))} 失效`);
  if (w.planPeak) out.push(`高峰时段至 ${hm.format(new Date(w.planPeak))}，同模型的其他套餐优先`);
  return out.join(" · ");
}

// a cap as it is set: 70, 99.9
const capText = (n: number) => String(Math.round(n * 10) / 10);

// capWhy is how the usage cap set on one holds it, in a few words: the
// window, its use and the cap, or that its next turn would pass it
function capWhy(w: Weighed): string {
  const cap = w.capped ?? 0;
  const of = w.capWindow ? `「${w.capWindow}」` : "用量窗口";
  const unit = w.capUnit ? ` ${w.capUnit}` : "";
  if (w.capAmount) return `${of}已用 ${w.capCount ?? 0}${unit}，到了上限 ${w.capAmount}${unit}`;
  const used = cap % 1 ? (w.used ?? 0).toFixed(1) : String(Math.round(w.used ?? 0));
  const whose = w.capOwn ? "该窗口" : "账号";
  if (w.capTurn && (w.used ?? 0) < cap) return `${of}已用 ${used}%，下一轮会超过${whose}的上限 ${capText(cap)}%`;
  return `${of}已用 ${used}%，到了${whose}的上限 ${capText(cap)}%`;
}

// leftWhy is why one weighed was left out of the request, in a few words
export function leftWhy(w: Weighed): string {
  if (w.barred) return "设为不提供这个模型";
  if (w.held) return w.heldBy ? `路由组 ${w.heldBy} 限定了账号` : "网关密钥不能用它";
  if (w.standIn) return "不接其他模型的请求";
  if (w.noCredits) return "没有余额";
  if (w.capped && w.capWindow) return capWhy(w);
  if (w.unlisted) return "不在 Agent 的可选列表里";
  if (w.pastCap) return "已超出设定的上限";
  return "这次未参与";
}

// leftSaid is leftWhy in full, for its title: a cap below 100% held
// back what the account is set to spend past 100%, and where the cap is
// changed
export function leftSaid(w: Weighed): string {
  const why = leftWhy(w);
  if (!w.capped || !w.capWindow || w.noCredits) return why;
  const spends = w.capSpends === "credits" ? "积分" : w.capSpends === "extra usage" ? "额外用量" : "";
  const where = w.capOwn ? `「供应商」中该账号的「${w.capWindow}」用量条` : "「供应商」中该账号的「用量上限」";
  return `${why}。${spends ? `窗口用满 100% 后才会消耗${spends}，当前上限会提前暂停该账号。` : ""}可在${where}修改`;
}

// keptWhy is why a conversation stayed with the one that answered it
// last, when it did
export function keptWhy(r: TraceRoute): string {
  const a = r.affinity;
  const lead = r.order[0];
  if (lead && a?.why === "probe") return `新一轮先问 ${who(lead)}，测量近期的响应速度`;
  if (lead && a?.why === "measured") return `上一轮测速结束，这一轮按速度优先问 ${who(lead)}`;
  if (!a?.kept || !a.last) return "";
  const w = r.order.find((x) => x.id === a.last);
  const name = w ? who(w) : a.last;
  const why = a.why === "cache" ? "它那里有这个会话的缓存" : a.why === "turn" ? "同一轮对话不换" : a.why === "session" ? "按会话保持" : "";
  return `这个会话上次由 ${name} 回答，继续先问它${why ? `：${why}` : ""}`;
}

// the runner-up a reason compares the first with: the next one that is
// neither a fallback nor resting
const second = (r: TraceRoute) => r.order.slice(1).find((x) => !x.fallback && !x.rest);

// firstWhy is why routing put the first where it did, in the plain cases
export function firstWhy(r: TraceRoute): string {
  const f = r.order[0];
  if (!f) return noneWhy(r);
  const w = who(f);
  if (r.order.length === 1) {
    if (f.rest) return `只有 ${w} 一个，虽在休息仍会尝试。`;
    return f.kind === "account" ? `${w} 是 ${r.model} 唯一启用的账号，无需选择。` : `${f.name} 只启用了一个密钥，无需选择。`;
  }
  if (f.rest) return `所有账号都在失败后休息，仍先试排第一的 ${w}。`;
  if (f.fallback) {
    const name = r.order.find((x) => !x.fallback)?.name || r.provider;
    return `${name} 正在休息，其备用 ${f.provider}/${f.model} 排第一。`;
  }
  const rested = r.order.filter((x) => x !== f && !x.fallback && x.rest).map(who);
  switch (r.group ? r.group.routing : f.routing) {
    case "order":
      return rested.length ? `按顺序：${rested.join("、")} 失败后休息中，${w} 是第一个可响应的。` : `按顺序：${w} 排第一，能响应就由它处理。`;
    case "drain":
      return `用完再换：当前用的是 ${w}，用完之前由它处理所有请求。`;
    case "pace-drain":
      return `到期前逐个用完：当前用的是 ${w}，它被选中是因为剩余额度 ÷ 距作废小时数最高，用完之前由它处理所有请求。`;
    case "rotate":
      return `轮流：本次轮到 ${w}，每个请求从下一个开始。`;
    case "weight":
      return `按权重：轮到 ${w} 的份额——每个${r.group ? "模型" : f.kind === "account" ? "账号" : "密钥"}按旁边设置的权重接请求。`;
    case "free":
      return `免费优先：${f.model} 在 ${w} 上不花额度，所以先于任何花额度的尝试。`;
    case "fast": {
      const n = second(r);
      const speed = (x: Weighed) => [x.lateTtft ? `首字 ${formatMs(x.lateTtft)}` : "", x.lateTps ? `${Math.round(x.lateTps)} tok/s` : ""].filter(Boolean).join("、");
      if (!speed(f)) return `速度优先：${w} 最近没有测过，轮到它重新测一次。`;
      return `速度优先：${w} 最近回答最快（${speed(f)}）${n && speed(n) ? `，次快的 ${who(n)} 是${speed(n)}` : ""}。`;
    }
    case "usage": {
      const n = second(r);
      if (f.known && f.used !== undefined) return `最少使用优先：${w} 的额度只用了 ${pct(f.used)}${n?.known && n.used !== undefined ? `，${who(n)} 已用 ${pct(n.used)}` : ""}。`;
      if (f.tokens !== undefined) return `最少使用优先：${w} 最近经手 ${formatTokens(f.tokens ?? 0)} token，最少${n?.tokens ? `（${who(n)} 是 ${formatTokens(n.tokens)}）` : ""}。`;
      return `最少使用优先：${w} 排第一。`;
    }
    case "pace": {
      if (f.pace && f.due) return `到期前用完：${w} 在 ${hm.format(new Date(f.due))} 重置前每小时还能用 ${f.pace.toFixed(1)}% 的额度，是所有账号里最多的${f.used !== undefined ? `（已用 ${pct(f.used)}）` : ""}。`;
      return `到期前用完：${w} 排第一。`;
    }
    case "cheap":
    case "free-cheap": {
      if (f.free) return `${w} 上的 ${f.model} 不花钱，排在付费的前面。`;
      if (f.price) {
        const n = second(r);
        return `最便宜优先：${w} 此刻每百万 token 输入 ${usd(f.price.input)}、输出 ${usd(f.price.output)}${n?.price ? `，${who(n)} 是 ${usd(n.price.input)} / ${usd(n.price.output)}` : ""}。`;
      }
      return `最便宜优先：${w} 排第一。`;
    }
    case "expiring":
      if (f.expires) return `免费额度先到期先用：${w} 的免费额度在 ${hm.format(new Date(f.expires))} 失效，最早。`;
      return `免费额度先到期先用：${w} 排第一。`;
  }
  if (f.kind === "key") return `${w} 排第一：密钥按顺序排，适合此请求的在前。`;
  return `${w} 排第一。`;
}

// promptOf is the prompt's tokens and how many came from the cache, by
// the request's billable tries; none when a vendor counts no cache
export function promptOf(r: TraceRoute) {
  let prompt = 0;
  let read = 0;
  for (const u of r.usage ?? []) {
    if (u.cache_unknown) continue;
    read += u.cache_read ?? 0;
    prompt += (u.in ?? 0) + (u.cache_read ?? 0) + (u.cache_write ?? 0);
  }
  return { prompt, read };
}


function answeredNote(r: TraceRoute, t: Try) {
  let s = r.tokens ? ` · ${formatTokens(r.tokens)} token` : "";
  if (t.ttft) s += ` · ${formatMs(t.ttft)} 后出首字`;
  const { prompt, read } = promptOf(r);
  if (prompt) s += ` · 缓存命中 ${formatPct(read / prompt)}`;
  return s;
}

// how long a rest lasts, coarse: seconds, minutes, or hours and minutes
function restFor(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s} 秒`;
  if (s < 3600) return `${Math.round(s / 60)} 分钟`;
  const m = Math.round(s / 60);
  return m % 60 ? `${Math.floor(m / 60)} 小时 ${m % 60} 分钟` : `${m / 60} 小时`;
}

function restHow(t: Try): string {
  const rest = t.rest;
  if (!rest) return "";
  const end = new Date(rest.until).getTime();
  const from = new Date(t.start).getTime() + (t.ms ?? 0);
  const d = restFor(end - from);
  const time = new Date(rest.until).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
  switch (rest.by) {
    case "retry-after":
      return `按供应商 Retry-After 的要求，它休息 ${d}`;
    case "credit":
      return "它先休息半小时，等人充值";
    case "window":
      return `它的额度用尽了：休息到额度在 ${time} 重置`;
    case "resets":
      return `它休息到 ${time}，供应商说那时额度重置`;
    case "quota":
      return "它休息 15 分钟：额度用尽，但没说何时重置";
    case "off":
      return "它不休息：它的提供方设为遇到这类错误后照常再问它";
    default:
      return `它休息 ${d}`;
  }
}

// trySaid is what a try answered, and what came of it
export function trySaid(r: TraceRoute, i: number): string {
  const t = r.tries[i];
  const name = tryWho(r, t);
  const agent = agentOf(r);
  const next = r.tries[i + 1];
  const nextWho = next ? tryWho(r, next) : "";
  if (!t.done) return `${name} 正在回答…`;
  if ((t.status ?? 0) < 400 && t.fail)
    return `${name} 开始回答后中断。${agent} 收到出错前已输出的内容；此会话的下一次请求不再固定交给 ${name}。`;
  if ((t.status ?? 0) < 400)
    return i > 0
      ? `${name} 用 ${formatMs(t.ms)} 完成回答${answeredNote(r, t)}。${agent} 只收到一次正常回复，看不到之前失败的 ${i} 次。`
      : `${name} 用 ${formatMs(t.ms)} 完成回答${answeredNote(r, t)}。`;
  const status = t.status ?? "";
  const fail = failWord(t.fail, t.rest);
  if (t.fail === "canceled") return `${name} 回答时 ${agent} 取消了请求：无人出错，不休息，也不再问其他账号。`;
  if (t.fail === "auth")
    return next ? `${name} 认证失败。请在 magpie 中重新登录；当前登录不再重试。请求已转给 ${nextWho}。` : `${name} 认证失败。请在 magpie 中重新登录；当前登录不再重试。没有其他账号可以回答。`;
  if (t.fail === "offline")
    return next
      ? `${name}：这台电脑没有网络，请求未到达供应商，已转给下一个。${name} 本身无问题，不休息：网络恢复后仍最先问它。`
      : `${name}：这台电脑没有网络，请求未到达供应商，且没有其他可尝试的，${agent} 收到该错误。${name} 本身无问题，不休息。`;
  if (t.fail === "proxy")
    return next
      ? `${name}：magpie 使用的代理未接受连接，请求未到达供应商，已转给下一个。${name} 本身无问题，不休息：代理恢复后仍最先问它。`
      : `${name}：magpie 使用的代理未接受连接，请求未到达供应商，且无其他可试，${agent} 收到此错误。请启动代理，或在设置中更换。`;
  if (t.gone) return `${name} 返回 ${status} · ${fail}，原定 ${formatMs(t.again)} 后重试，但 ${agent} 在此之前取消了请求，因此不再重试。`;
  if (t.again && t.kept)
    return `${name} 返回 ${status} · ${fail}，这可能是暂时性错误。会话因其供应商缓存的内容而保持在 ${name}，所以 ${formatMs(t.again)} 后再问它一次，仍失败才转给其他。`;
  if (t.again) return `${name} 返回 ${status} · ${fail}，且无其他可问；这可能是暂时性错误，${formatMs(t.again)} 后重试一次，此时尚未向 ${agent} 发送任何回复。`;
  if (!next && !r.done) return `${name} 返回 ${status}。`;
  const how = restHow(t);
  if (next)
    return how
      ? `${name} 返回 ${status} · ${fail}。${how}；请求在回复到达 ${agent} 前转给 ${nextWho}。`
      : `${name} 返回 ${status}，请求在回复到达 ${agent} 前转给 ${nextWho}。${name} 不因此休息。`;
  if (how) return `${name} 返回 ${status} · ${fail}。${how}；且无其他可试，${agent} 收到此错误。`;
  return i >= r.order.length - 1
    ? `${name} 返回 ${status}，且无其他可试，${agent} 收到此错误。`
    : `${name} 返回 ${status}，换账号也无法解决，${agent} 收到此错误。`;
}

// the vendor's words, as a failed try's step quotes them
export function saidOf(t: Try) {
  const e = t.error ?? "";
  return e.length > 600 ? `${e.slice(0, 600)}…` : e;
}

// where a try's time went: magpie's own, the network's on the way out and
// the vendor's, the parts that took none left out (gateway.TryNet)
export function timeParts(t: Try, masking = 0): TimePart[] {
  const out: TimePart[] = [];
  const add = (who: TimePart["who"], label: string, ms: number) => {
    if (ms >= 0.1) out.push({ who, label, ms });
  };
  add("magpie", "脱敏", masking);
  const n = t.net;
  if (!n) return out;
  add("magpie", "排队等空位", t.queued ?? 0);
  add("magpie", "magpie 内耗时", n.own ?? 0);
  add("net", "之前的请求", n.before ?? 0);
  if ((n.pool ?? 0) >= 1) add("net", "等待连接", n.pool ?? 0);
  add("net", "DNS", n.dns ?? 0);
  add("net", "建立连接", n.connect ?? 0);
  add("net", "TLS", n.tls ?? 0);
  add("net", "发送请求", n.send ?? 0);
  add("vendor", "供应商（首字节）", n.wait ?? 0);
  const head = n.head ?? 0;
  if ((t.ttft ?? 0) > 0) {
    add("vendor", "首字耗时", (t.ttft ?? 0) - head);
    add("vendor", "流式输出", (t.ms ?? 0) - (t.ttft ?? 0));
  } else add("vendor", "读取回复", (t.ms ?? 0) - head);
  return out;
}



