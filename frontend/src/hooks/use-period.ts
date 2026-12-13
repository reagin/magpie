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

const known = (p: string | null): p is Period => !!p && (periodItems.some((i) => i.value === p) || rangeOf(p) !== null);

// usePeriod is the usage pages' period, kept in the address so the
// overview and the requests show the same one
export function usePeriod(): [Period, (p: Period) => void] {
  const [params, setParams] = useSearchParams();
  const p = params.get("period");
  const period = known(p) ? p : "today";
  return [period, (next) => setParams((q) => { q.set("period", next); q.delete("offset"); return q; }, { replace: true })];
}
