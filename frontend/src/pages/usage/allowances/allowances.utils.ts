import type { Allowance, QuotaPoint, QuotaWindow } from "@/api/usage.api";
import { windowElapsed } from "@/utils/quota";

const DAY = 86_400_000;
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
const weekday = new Intl.DateTimeFormat("zh-CN", { weekday: "short" });
const monthDay = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" });
const full = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

// fullTime is a time in full, for a hover
export const fullTime = (t: string | number) => full.format(new Date(t));

// resetClock is when a reset falls, as near as it is: 14:30, 明天 09:00,
// 周四 14:30 within this week, else 10月12日 08:05
export function resetClock(t: string | number, now = Date.now()): string {
  const at = new Date(t);
  const time = clock.format(at);
  const day = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const days = Math.round((day(at) - day(new Date(now))) / DAY);
  if (days <= 0) return time;
  if (days === 1) return `明天 ${time}`;
  if (days <= 6 - ((new Date(now).getDay() + 6) % 7)) return `${weekday.format(at)} ${time}`;
  return `${monthDay.format(at)} ${time}`;
}

// untilText is how far off a time is: 25 分钟后, 3 小时后, 2 天后
export function untilText(t: string | number, now = Date.now()): string {
  const ms = new Date(t).getTime() - now;
  if (ms <= 0) return "重置时间已过";
  const m = Math.max(1, Math.round(ms / 60_000));
  if (m < 60) return `${m} 分钟后`;
  const h = Math.round(m / 60);
  return h < 48 ? `${h} 小时后` : `${Math.round(h / 24)} 天后`;
}

// agoText is how long ago a time was: 刚刚, 3 分钟前, 2 小时前, 4 天前
export function agoText(t: string | number, now = Date.now()): string {
  const s = (now - new Date(t).getTime()) / 1000;
  if (s < 60) return "刚刚";
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`;
  if (s < DAY / 1000) return `${Math.floor(s / 3600)} 小时前`;
  return `${Math.floor(s / 86_400)} 天前`;
}

// the meter's colour by how much is used, as every allowance meter: the
// data scale's first colour, warning from 70%, danger from 90%; the
// figure turns with it
export const fillOf = (used: number) => (used >= 90 ? "bg-destructive" : used >= 70 ? "bg-warning" : "bg-chart-1");
export const saidOf = (used: number) => (used >= 90 ? "text-destructive" : used >= 70 ? "text-warning" : "text-text-secondary");

// Pace is how far a window's use is ahead of (over) or behind an even
// pace through its time, in points of a percent
export type Pace = { n: number; over: boolean; by: number };

// paceOf is a window's pace, signed as the cards read (left flips it);
// null where its time isn't known
export function paceOf(w: QuotaWindow, left: boolean): Pace | null {
  const gone = windowElapsed(w);
  if (gone === null || w.text) return null;
  const d = Math.round(Math.max(0, Math.min(100, w.used)) - gone * 100);
  return { n: left ? -d : d, over: d > 0, by: Math.abs(d) };
}

// paceText is a pace as its number: +12%, −8% (a true minus), ±0%
export const paceText = (n: number) => (n > 0 ? "+" : n < 0 ? "−" : "±") + Math.abs(n) + "%";

// paceTip is what a pace means
export function paceTip(p: Pace): string {
  if (p.over) return `比匀速多用了 ${p.by}%：按这个速度，会在重置前用完`;
  if (p.by > 0) return `比匀速少用了 ${p.by}%：按这个速度，能撑到重置`;
  return "正好是匀速";
}

// the plans a vendor names by its own code, in the words it sells them by
const PLAN_NAMES: Record<string, string> = { prolite: "Pro 100", promax: "Pro 500" };

// planText is a card's plan and its paid time: Plus · 1月7日续费 (it
// renews), 1月7日到期 (it doesn't), else 有效期至1月7日
export function planText(a: Allowance): string {
  const name = a.plan ? (PLAN_NAMES[a.plan.toLowerCase()] ?? (/^[a-z]/.test(a.plan) && a.plan === a.plan.toLowerCase() ? a.plan[0].toUpperCase() + a.plan.slice(1) : a.plan)) : "";
  const day = a.until ? new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric" }).format(new Date(a.until)) : "";
  const term = !day ? "" : a.renew === "auto" ? `${day}续费` : a.renew === "off" ? `${day}到期` : `有效期至${day}`;
  return [name, term].filter(Boolean).join(" · ");
}

const ms = (t?: string) => (t ? new Date(t).getTime() : NaN);

// Cycle is the window's cycle a line is in now: its start and reset
export type Cycle = { start: number; reset: number | null };

// cycleOf is the cycle of a line's last reading, else its first reading
export function cycleOf(points: QuotaPoint[]): Cycle {
  const last = points[points.length - 1];
  const start = ms(last?.start);
  return { start: Number.isNaN(start) ? ms(points[0]?.at) : start, reset: Number.isNaN(ms(last?.resetsAt)) ? null : ms(last.resetsAt) };
}

// cycleBreak is whether b is read in a cycle after a's
export const cycleBreak = (a: QuotaPoint, b: QuotaPoint) => !!a.start && !!b.start && a.start !== b.start;

// etaText is the pace of a line's current cycle as one phrase, as a least
// squares fit of its readings since it last rose says it: when it runs
// out, or that it lasts past the reset; "" where too little is read
export function etaText(points: QuotaPoint[], now = Date.now()): string {
  const c = cycleOf(points);
  if (c.reset !== null && c.reset <= now) return "";
  const cycle = points.filter((p) => ms(p.at) >= c.start && ms(p.at) <= now);
  let i = cycle.length - 1;
  while (i > 0 && cycle[i - 1].left >= cycle[i].left && now - ms(cycle[i - 1].at) <= 3 * DAY) i--;
  const pts = cycle.slice(i);
  const last = pts[pts.length - 1];
  if (!last || !(last.left > 0)) return "";
  const long = c.reset !== null && c.reset - c.start > DAY;
  let t0: number, y0: number, slope: number;
  if (pts.length >= 3 && ms(last.at) - ms(pts[0].at) >= (long ? DAY : 3_600_000)) {
    t0 = ms(pts[0].at);
    let sx = 0, sy = 0, sxx = 0, sxy = 0;
    for (const p of pts) {
      const x = (ms(p.at) - t0) / DAY;
      sx += x;
      sy += p.left;
      sxx += x * x;
      sxy += x * p.left;
    }
    const n = pts.length;
    const den = n * sxx - sx * sx;
    if (!(den > 0)) return "";
    slope = (n * sxy - sx * sy) / den;
    y0 = (sy - slope * sx) / n;
  } else if (long && i === 0 && last.start && ms(last.at) - c.start >= DAY) {
    t0 = c.start;
    y0 = 100;
    slope = (last.left - 100) / ((ms(last.at) - c.start) / DAY);
  } else return "";
  if (!(slope < 0)) return c.reset !== null ? "按此速度，能撑到重置" : "";
  const out = t0 + (-y0 / slope) * DAY;
  if (!(out > now)) return "";
  if (c.reset !== null && out >= c.reset) return "按此速度，能撑到重置";
  return `按此速度，预计 ${resetClock(Math.max(out, now + 60_000), now)} 用完`;
}

// curveTime is a curve's end as its axis says it: 现在, 14:30 today, else
// 12/19 14:30
export function curveTime(t: number, now = Date.now()): string {
  if (Math.abs(t - now) < 60_000) return "现在";
  const d = new Date(t);
  return d.toDateString() === new Date(now).toDateString() ? clock.format(d) : `${monthDay.format(d)} ${clock.format(d)}`;
}

// —— which cards the Overview draws, and how ——

// cardId is a card as the tray and the hidden list know it: the provider,
// then its key's fingerprint or its account
export const cardId = (a: Allowance) => a.provider + (a.key ? `|${a.key}` : a.user ? `|${a.user}` : "");
// cardKind is what a card shows: a plan's windows, or a balance alone
export const cardKind = (a: Allowance) => (a.balance && !a.windows.length && !a.plan ? "balance" : "plan");
// hideKey is a card as Settings' usageCardsHidden keeps it
export const hideKey = (a: Allowance) => `${cardId(a)}|${cardKind(a)}`;
// spendKey is a spent-only card's, which has no account
export const spendKey = (provider: string) => `${provider}|spend`;
// windowGroup is the row a window is hidden by: its pool's or model
// family's, else its own name
export const windowGroup = (w: QuotaWindow) => w.pool || w.family || w.name;
// rowKey is a row of every card of provider, as usageWindowsHidden keeps it
export const rowKey = (provider: string, group: string) => `${provider}|${group}`;
// acctKey is an account across reads, for what is folded
export const acctKey = (a: Allowance) => `${a.provider}\n${(a.user ?? "").toLowerCase()}`;

// withoutHiddenRows is a less the rows hidden, unless that leaves none
export function withoutHiddenRows(a: Allowance, hidden: Set<string>): Allowance {
  if (!hidden.size || a.error || !a.windows.length) return a;
  const ws = a.windows.filter((w) => !hidden.has(rowKey(a.provider, windowGroup(w))));
  return ws.length && ws.length < a.windows.length ? { ...a, windows: ws } : a;
}

// CardGroup is one card of the grid: a provider's accounts (one, or
// several signed in), and the providers' shown inside it (bound)
export type CardGroup = { provider: string; name: string; icon: string; subs: Allowance[]; bound: Allowance[][] };

// boundTo is the provider a's cards are shown inside, or "": one bound to
// itself, to one bound on, or to one with no card here is shown on its own
function boundTo(provider: string, bound: Record<string, string>, has: Set<string>): string {
  const to = bound[provider];
  return to && to !== provider && !bound[to] && has.has(to) ? to : "";
}

// groupCards is the Overview's cards, as list has them: each provider's
// accounts on one card, a bound provider's inside the card of the one it
// is bound to
export function groupCards(list: Allowance[], bound: Record<string, string>): CardGroup[] {
  const has = new Set(list.map((a) => a.provider));
  const groups: CardGroup[] = [];
  const inside = new Map<string, Map<string, Allowance[]>>();
  for (const a of list) {
    const to = boundTo(a.provider, bound, has);
    if (to) {
      const of = inside.get(to) ?? inside.set(to, new Map()).get(to)!;
      of.set(a.provider, [...(of.get(a.provider) ?? []), a]);
      continue;
    }
    const g = a.user ? groups.find((x) => x.provider === a.provider && x.subs[0].user) : undefined;
    if (g) g.subs.push(a);
    else groups.push({ provider: a.provider, name: a.name, icon: a.icon, subs: [a], bound: [] });
  }
  for (const g of groups) {
    const of = inside.get(g.provider);
    if (of) g.bound = [...of.values()];
  }
  return groups;
}

// lastServed is the account of several that answered last, the one in
// full by default
export function lastServed(subs: Allowance[]): Allowance {
  let pick = subs[0];
  for (const a of subs) if (a.lastServedAt && (!pick.lastServedAt || a.lastServedAt > pick.lastServedAt)) pick = a;
  return pick;
}

// —— the curve's span and the cycles recorded ——

// Range is how far back the curves go: off, the current cycle, or days
export type Range = "off" | "cycle" | "2d" | "7d" | "30d";
export const RANGES: { value: Range; label: string }[] = [
  { value: "off", label: "关闭" },
  { value: "2d", label: "2 天" },
  { value: "cycle", label: "本周期" },
  { value: "7d", label: "7 天" },
  { value: "30d", label: "30 天" },
];
export const rangeDays = (r: Range) => Number.parseInt(r) || 0;

// Recorded is one cycle of a window as its readings recorded it
export type Recorded = { id: string; start: number; end: number; points: QuotaPoint[] };

// recordedCycles are a line's cycles, oldest first: its readings split
// where the cycle they were read in changes
export function recordedCycles(points: QuotaPoint[]): Recorded[] {
  const out: Recorded[] = [];
  let c: Recorded | null = null;
  for (let i = 0; i < points.length; i++) {
    const p = points[i];
    if (!c || cycleBreak(points[i - 1], p)) {
      const start = ms(p.start);
      c = { id: p.at, start: Number.isNaN(start) ? ms(p.at) : start, end: ms(p.resetsAt) || ms(p.at), points: [] };
      out.push(c);
    }
    c.points.push(p);
    c.end = Number.isNaN(ms(p.resetsAt)) ? ms(p.at) : ms(p.resetsAt);
  }
  return out;
}

// longestLine is the line of the longest window, whose cycles the picker
// offers (usually the week)
export function longestLine<T extends { points: QuotaPoint[] }>(lines: T[]): T {
  const span = (l: T) => Math.max(0, ...l.points.map((p) => (p.start && p.resetsAt ? ms(p.resetsAt) - ms(p.start) : 0)));
  return lines.reduce((a, b) => (span(b) > span(a) ? b : a));
}

// pastCycles are the cycles of the longest line before the one running,
// newest first
export function pastCycles(points: QuotaPoint[], now = Date.now()): Recorded[] {
  const all = recordedCycles(points);
  return all.filter((c, i) => i < all.length - 1 || c.end <= now).reverse();
}

// cycleSpan is a recorded cycle as its picker names it: 12/5 12:41 – 12/12 12:41
export const cycleSpan = (c: Recorded) => `${monthDay.format(new Date(c.start))} ${clock.format(new Date(c.start))} – ${monthDay.format(new Date(c.end))} ${clock.format(new Date(c.end))}`;
