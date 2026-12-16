// How an account's plan and allowance windows read, wherever they show:
// the Providers rows, a provider's accounts, the Usage page.

import { formatPct } from "./format";

// a window as its times say it; every field may be missing
type Timed = { startsAt?: string; resetsAt?: string; unlimited?: boolean; notReadSince?: string };

const WINDOW_NAMES: Record<string, string> = { "5 hours": "5 小时", "5h": "5 小时", "7 days": "7 天", Weekly: "每周", Daily: "每日", Month: "本月", Monthly: "每月", Credits: "积分", credits: "积分", "Extra usage": "额外用量" };

// windowName is a vendor's window name in the interface's words where
// magpie knows it ("7 days": 7 天), else as the vendor wrote it
export function windowName(name: string): string {
  return WINDOW_NAMES[name] ?? name;
}

// windowLength is how long a window runs, in ms, where its start and reset
// are both known; null else
export function windowLength(w: Timed): number | null {
  if (!w.startsAt || !w.resetsAt) return null;
  const n = new Date(w.resetsAt).getTime() - new Date(w.startsAt).getTime();
  return n > 0 ? n : null;
}

// windowElapsed is how far through its time a window is, 0 to 1, where
// its start and reset are both known and its reading is current
export function windowElapsed(w: Timed): number | null {
  const n = windowLength(w);
  if (n === null || w.unlimited || w.notReadSince) return null;
  return Math.max(0, Math.min(1, (Date.now() - new Date(w.startsAt!).getTime()) / n));
}

// planName is a plan as a vendor names it, its first letter raised where
// the vendor wrote it all in lower case ("plus": Plus); a name of its own
// case ("Token Plan") stays as it is
export function planName(plan: string): string {
  return /^[a-z]/.test(plan) && plan === plan.toLowerCase() ? plan[0].toUpperCase() + plan.slice(1) : plan;
}

const at = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });
const DAY = 86_400_000;

// atOf is a time as a window's reset or a reading says it (12/19 12:41)
export function atOf(t: string | number): string {
  return at.format(new Date(t));
}

// fromNow is how far off a time is, as a reset says it: in minutes, hours
// or days
export function fromNow(t: string | number): string {
  const ms = new Date(t).getTime() - Date.now();
  if (ms <= 0) return "即将";
  const m = Math.round(ms / 60_000);
  if (m < 60) return `${Math.max(1, m)} 分钟后`;
  const h = Math.round(m / 60);
  return h < 48 ? `${h} 小时后` : `${Math.round(ms / DAY)} 天后`;
}

// windowLines are a window's hover, a line each: what is used and how far
// its time has got, the cap the user set on it (cap, a share 0.1–99.9, or
// capAmount, a count of its unit) and when it starts over; or that it
// started over and hasn't been read since
export function windowLines(w: Timed & { name: string; used: number }, cap?: number | null, capAmount?: number | null): string[] {
  const name = windowName(w.name);
  if (w.notReadSince) return [`${name} · 已重置，之后还没读到新的用量`];
  const elapsed = windowElapsed(w);
  const lines = [`${name} · 已用 ${formatPct(w.used / 100)}${elapsed === null ? "" : ` · 时间已过 ${formatPct(elapsed)}`}`];
  if (capAmount) lines.push(`上限 ${capAmount}：用到后不再把请求路由到这个账号，直到窗口重置`);
  else if (cap && cap < 100) lines.push(`上限 ${cap}%：用到后不再把请求路由到这个账号，直到窗口重置`);
  if (w.resetsAt) lines.push(`${atOf(w.resetsAt)} 重置（${fromNow(w.resetsAt)}）`);
  return lines;
}
