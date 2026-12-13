import type { KeyLimit } from "@/api/caller-keys.api";

export type Period = KeyLimit["period"];

// LimitDraft is one of a key's limits as its editor holds it: the words
// typed for its cycle and caps, and what the editor shows but doesn't
// change (the models it counts, an account's window). at is its place in
// the key's list as kept, for what it has used; none for one added here.
export type LimitDraft = {
  period: Period;
  n: string;
  cost: string;
  tokens: string;
  rest: Pick<KeyLimit, "models" | "account" | "accountWindow" | "usedPct">;
  at?: number;
};

export const periodChoices: { value: Period; label: string }[] = [
  { value: "day", label: "每天" },
  { value: "week", label: "每周" },
  { value: "month", label: "每月" },
  { value: "hours", label: "每隔几小时" },
  { value: "days", label: "每隔几天" },
  { value: "total", label: "累计" },
];

// the longest cycles magpie takes (access.MaxHours, MaxDays)
const most = { hours: 8760, days: 3650 };

const units: [RegExp, number][] = [[/亿$/, 1e8], [/万$/, 1e4], [/b$/i, 1e9], [/m$/i, 1e6], [/k$/i, 1e3]];

// parseTokens is a token count as typed: 2000000, 2,000,000, 2M, 500K,
// 200万 or 1亿; NaN for what isn't one, 0 for nothing
export function parseTokens(s: string): number {
  let t = s.trim().replace(/[,\s_]/g, "");
  if (!t) return 0;
  let times = 1;
  for (const [re, n] of units) {
    if (re.test(t)) {
      t = t.replace(re, "");
      times = n;
      break;
    }
  }
  if (!/^\d+(\.\d+)?$/.test(t)) return NaN;
  return Math.round(Number(t) * times);
}

// tokenText is a cap in its shortest exact words: 2M, 500K, 1234
export function tokenText(n: number | undefined): string {
  if (!n) return "";
  for (const [suffix, size] of [["B", 1e9], ["M", 1e6], ["K", 1e3]] as const) {
    if (n >= size && (n / size) * 100 === Math.round((n / size) * 100)) return `${n / size}${suffix}`;
  }
  return String(n);
}

export function draftOf(l: KeyLimit, at?: number): LimitDraft {
  return {
    period: l.period,
    n: String(l.period === "hours" ? (l.hours ?? 1) : l.period === "days" ? (l.days ?? 1) : ""),
    cost: l.cost ? String(l.cost) : "",
    tokens: tokenText(l.tokens),
    rest: { models: l.models, account: l.account, accountWindow: l.accountWindow, usedPct: l.usedPct },
    at,
  };
}

// a new limit, in the first window none of the others counts in: a month,
// then a day, a week, five hours, a week of days, all time
export function blankLimit(others: LimitDraft[] = []): LimitDraft {
  const taken = (p: Period, n = "") => others.some((l) => l.period === p && (l.n || "") === n);
  const [period, n] = ([["month"], ["day"], ["week"], ["hours", "5"], ["days", "7"], ["total"]] as [Period, string?][]).find(([p, n]) => !taken(p, n)) ?? ["month"];
  return { period, n: n ?? "", cost: "", tokens: "", rest: {} };
}

// a draft whose words went wrong: the field to mark, and why
export type LimitFault = { field: string; message: string };

// limitsFrom is the drafts as the limits a key keeps, each with
// cacheReads, or the first field that is wrong
export function limitsFrom(drafts: LimitDraft[], cacheReads: boolean): KeyLimit[] | LimitFault {
  const out: KeyLimit[] = [];
  for (const [i, d] of drafts.entries()) {
    const l: KeyLimit = { period: d.period, ...d.rest };
    if (d.period === "hours" || d.period === "days") {
      const n = Number(d.n);
      if (!Number.isInteger(n) || n < 1 || n > most[d.period]) {
        return { field: `limit-${i}-n`, message: `周期是 1 到 ${most[d.period]} 之间的整${d.period === "hours" ? "小时" : "天"}数` };
      }
      l[d.period] = n;
    }
    const cost = d.cost.trim() ? Number(d.cost) : 0;
    if (!Number.isFinite(cost) || cost < 0) return { field: `limit-${i}-cost`, message: "费用上限是一个不小于 0 的数" };
    const tokens = parseTokens(d.tokens);
    if (Number.isNaN(tokens)) return { field: `limit-${i}-tokens`, message: "Token 上限写成数字，可以带 K、M、万或亿" };
    if (!cost && !tokens && !d.rest.usedPct) return { field: `limit-${i}-cost`, message: "给这条限额填上费用或 token 上限，或者删去它" };
    if (cost) l.cost = cost;
    if (tokens) {
      l.tokens = tokens;
      l.cacheReads = cacheReads || undefined;
    }
    const twin = out.findIndex((o) => o.period === l.period && o.hours === l.hours && o.days === l.days && o.account === l.account && o.accountWindow === l.accountWindow && (o.models ?? []).join() === (l.models ?? []).join());
    if (twin >= 0) return { field: `limit-${i}-cost`, message: `和第 ${twin + 1} 条的周期相同，把上限合到一条里` };
    out.push(l);
  }
  return out;
}
