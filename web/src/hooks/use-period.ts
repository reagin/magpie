import { useSearchParams } from "react-router";
import type { Period } from "@/api/usage.api";

const periods: Period[] = ["today", "7d", "30d", "all"];

export const periodItems: { value: Period; label: string }[] = [
  { value: "today", label: "今天" },
  { value: "7d", label: "7 天" },
  { value: "30d", label: "30 天" },
  { value: "all", label: "全部" },
];

// usePeriod is the usage pages' period, kept in the address so the
// overview and the requests show the same one
export function usePeriod(): [Period, (p: Period) => void] {
  const [params, setParams] = useSearchParams();
  const p = params.get("period") as Period | null;
  const period = p && periods.includes(p) ? p : "today";
  return [period, (next) => setParams((q) => { q.set("period", next); q.delete("offset"); return q; }, { replace: true })];
}
