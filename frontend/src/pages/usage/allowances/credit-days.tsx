import type { DailyCredits, Period } from "@/api/usage.api";

const dayName = new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric" });
const keyOf = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
const noon = (key: string) => new Date(`${key}T12:00:00`);

// daysOf is how many days back the period goes, ending today or at its
// own end, the first from when counting began for 全部; 120 at most
function daysOf(period: Period, since: string): { n: number; last: Date } {
  const today = new Date();
  today.setHours(12, 0, 0, 0);
  const range = /^(\d{4}-\d{2}-\d{2})\.\.(\d{4}-\d{2}-\d{2})$/.exec(period);
  if (range) return { n: Math.min(120, Math.round((noon(range[2]).getTime() - noon(range[1]).getTime()) / 86_400_000) + 1), last: noon(range[2]) };
  const hours = /^last:(\d+)h$/.exec(period);
  const n = period === "today" ? 1 : period === "7d" ? 7 : period === "30d" ? 30 : hours ? Math.ceil(Number(hours[1]) / 24) + 1 : Math.round((today.getTime() - noon(since).getTime()) / 86_400_000) + 1;
  return { n: Math.min(120, Math.max(1, n)), last: today };
}

// CreditDays is a window's credits (or money) used each day of the period,
// as magpie counted them from its readings: the sum in its head, a bar a
// day under it, the days before counting began faint and empty
export function CreditDays({ daily, named, period }: { daily: DailyCredits; named: boolean; period: Period }) {
  const by = new Map(daily.days.map((d) => [d.day, d.used]));
  const { n, last } = daysOf(period, daily.since);
  const list = Array.from({ length: n }, (_, i) => {
    const d = new Date(last);
    d.setDate(d.getDate() - (n - 1 - i));
    const k = keyOf(d);
    return { k, d, used: by.get(k) ?? 0, known: k >= daily.since };
  });
  const num = (v: number) => {
    if (daily.unit)
      try {
        return new Intl.NumberFormat("zh-CN", { style: "currency", currency: daily.unit.toUpperCase() }).format(v);
      } catch {
        // a unit that isn't a currency reads as a number
      }
    return (Math.round(v * 100) / 100).toLocaleString("zh-CN");
  };
  const sum = list.reduce((a, d) => a + d.used, 0);
  const peak = Math.max(0, ...list.map((d) => d.used));
  const since = dayName.format(noon(daily.since));
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <div className="flex min-w-0 items-baseline justify-between gap-2 text-2xs">
        <span className="truncate text-muted-foreground" title={`按 magpie 对供应商用量的读数计算，从${since}开始；magpie 没在读的时候用掉的，算在下次读到的那天`}>
          {daily.unit ? "每天花掉的金额" : "每天用掉的积分"}
          {named && daily.window ? ` · ${daily.window}` : ""}
        </span>
        <span className="shrink-0 font-semibold text-text-secondary tabular-nums">{n > 1 ? `${n} 天共 ${num(sum)}` : `今天 ${num(sum)}`}</span>
      </div>
      {n > 1 && (
        <div className="flex h-6 items-end gap-px">
          {list.map((d) => (
            <span
              key={d.k}
              className="flex h-full min-w-0 flex-1 items-end rounded-[2px] bg-foreground/[.04]"
              title={d.known ? `${dayName.format(d.d)}：${num(d.used)}` : `${dayName.format(d.d)}：没有统计，magpie 从${since}开始统计`}
            >
              <i className="w-full rounded-[2px] bg-chart-1" style={{ height: d.known && peak ? `${Math.max(d.used ? 6 : 0, (100 * d.used) / peak).toFixed(1)}%` : "0%" }} />
            </span>
          ))}
        </div>
      )}
      {daily.since > list[0].k && <span className="text-2xs text-text-faint">从{since}开始统计</span>}
    </div>
  );
}
