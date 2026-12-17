import { useSearchParams } from "react-router";
import type { Period } from "@/api/usage.api";

export const periodItems: { value: Period; label: string }[] = [
  { value: "today", label: "今天" },
  { value: "last:24h", label: "24 小时" },
  { value: "7d", label: "7 天" },
  { value: "30d", label: "30 天" },
  { value: "all", label: "全部" },
];

const day = /^\d{4}-\d{2}-\d{2}$/;

// the days a picked period runs, first and last; null for any other
export function rangeOf(p: string): [string, string] | null {
  const [a, b] = p.split("..");
  return b !== undefined && day.test(a) && day.test(b) ? (a <= b ? [a, b] : [b, a]) : null;
}

// whether a period holds a day
function holds(p: Period, d: string): boolean {
  const r = rangeOf(p);
  if (r) return d >= r[0] && d <= r[1];
  const [y, m, dd] = d.split("-").map(Number);
  const now = new Date();
  const ago = Math.round((new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime() - new Date(y, m - 1, dd).getTime()) / 86_400_000);
  return p === "all" || ago <= 0 || (p === "last:24h" && ago <= 1) || (p === "7d" && ago < 7) || (p === "30d" && ago < 30);
}

// periodHolding is the period to show a day's calls in: p when it holds
// the day, else the shortest preset that does
export function periodHolding(p: Period, d: string): Period {
  return holds(p, d) ? p : ((["today", "7d", "30d"] as const).find((x) => holds(x, d)) ?? "all");
}

const known = (p: string | null): p is Period => !!p && (periodItems.some((i) => i.value === p) || rangeOf(p) !== null);

// the period last picked, which a page opened without one in its
// address shows
const lastKey = "magpie.period";

function lastPeriod(): Period {
  const p = localStorage.getItem(lastKey);
  return known(p) ? p : "today";
}

// usePeriod is the observing pages' period: usage, its requests and the
// context. It is kept in the address, so a link carries it, and the last
// picked is kept besides, so each of them opened from the sidebar shows
// the one the others did.
export function usePeriod(): [Period, (p: Period) => void] {
  const [params, setParams] = useSearchParams();
  const p = params.get("period");
  const period = known(p) ? p : lastPeriod();
  return [
    period,
    (next) => {
      localStorage.setItem(lastKey, next);
      setParams((q) => { q.set("period", next); q.delete("offset"); return q; }, { replace: true });
    },
  ];
}
