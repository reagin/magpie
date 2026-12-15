// One format for numbers, money, times and ids across the page (DESIGN.md).

const intFmt = new Intl.NumberFormat("zh-CN");

export function formatInt(n: number | undefined): string {
  return intFmt.format(n ?? 0);
}

// a token count, shortened past ten thousand: 12.3K, 4.5M
export function formatTokens(n: number | undefined): string {
  const v = n ?? 0;
  if (Math.abs(v) < 10_000) return intFmt.format(v);
  if (Math.abs(v) < 1_000_000) return `${(v / 1000).toFixed(1)}K`;
  if (Math.abs(v) < 1_000_000_000) return `${(v / 1_000_000).toFixed(1)}M`;
  return `${(v / 1_000_000_000).toFixed(2)}B`;
}

// a figure on a chart's axis: short, and written alike up and down it,
// so 10K sits over 5K rather than over 5,000; a unit after it with its
// space (bytes: 5 KB)
export function formatAxis(v: number, unit?: "bytes"): string {
  const a = Math.abs(v);
  const short = (x: number) => String(Number(x.toFixed(1)));
  const [n, suffix] = a < 1000 ? [String(Math.round(v)), ""] : a < 1_000_000 ? [short(v / 1000), "K"] : a < 1_000_000_000 ? [short(v / 1_000_000), "M"] : [short(v / 1_000_000_000), unit ? "G" : "B"];
  return unit ? `${n} ${suffix}B` : `${n}${suffix}`;
}

// a cost in its currency, by its own symbol ($, ¥): small ones to four
// places, so a cheap call is not 0.00
export function formatMoney(n: number | undefined, currency = "USD"): string {
  const v = n ?? 0;
  return new Intl.NumberFormat("zh-CN", { style: "currency", currency, currencyDisplay: "narrowSymbol", maximumFractionDigits: Math.abs(v) < 1 ? 4 : 2 }).format(v);
}

export function formatMs(ms: number | undefined): string {
  const v = ms ?? 0;
  if (v < 1000) return `${Math.round(v)} ms`;
  return `${(v / 1000).toFixed(v < 10_000 ? 2 : 1)} s`;
}

const dateTime = new Intl.DateTimeFormat("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });

export function formatDateTime(t: string | number | Date | undefined): string {
  if (!t) return "—";
  const d = new Date(t);
  return Number.isNaN(d.getTime()) ? "—" : dateTime.format(d);
}

// how long ago t was, in a few words
export function formatAgo(t: string | number | Date | undefined): string {
  if (!t) return "—";
  const s = (Date.now() - new Date(t).getTime()) / 1000;
  if (Number.isNaN(s)) return "—";
  if (s < 60) return "刚刚";
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`;
  if (s < 86_400) return `${Math.floor(s / 3600)} 小时前`;
  return `${Math.floor(s / 86_400)} 天前`;
}

// a size in bytes, in the unit that keeps it short: 812 B, 13.4 KB, 2.1 MB
export function formatBytes(n: number | undefined): string {
  const v = n ?? 0;
  if (v < 1000) return `${Math.round(v)} B`;
  if (v < 1_000_000) return `${(v / 1000).toFixed(v < 10_000 ? 1 : 0)} KB`;
  if (v < 1_000_000_000) return `${(v / 1_000_000).toFixed(1)} MB`;
  return `${(v / 1_000_000_000).toFixed(2)} GB`;
}

// a model's context window in words: the tokens it holds and, when its
// whole window is larger than what a prompt may hold (GPT-5.4 on:
// 1,050,000, a prompt up to 922,000), that limit too
export function formatWindow(context: number, whole?: number): string {
  const at = (n: number) => n.toLocaleString("zh-CN");
  return whole && whole > context ? `${at(whole)} tokens，输入最多 ${at(context)}` : `${at(context)} tokens`;
}

// a share (0 to 1) as a percent, whole unless it would say 0% or 100% of
// something not none or all
export function formatPct(x: number): string {
  const p = x * 100;
  if (p > 0 && p < 1) return `${p.toFixed(1)}%`;
  if (p > 99 && p < 100) return `${p.toFixed(1)}%`;
  return `${Math.round(p)}%`;
}

// a session's id as the page names it: its first eight characters, the
// ones magpie numbers itself without their shared "magpie-" prefix, so two
// sessions never read alike
export function formatSessionId(id: string): string {
  return id.replace(/^magpie-/, "").slice(0, 8);
}
