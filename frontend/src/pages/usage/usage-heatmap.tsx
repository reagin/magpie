import { useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { getHeatmap, type Heatmap } from "@/api/usage.api";
import { Segmented } from "@/components/segmented";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatTokens } from "@/utils/format";

type Metric = "tokens" | "calls" | "cost";
const metricItems: { value: Metric; label: string }[] = [
  { value: "tokens", label: "Token" },
  { value: "calls", label: "请求" },
  { value: "cost", label: "费用" },
];
type Day = Heatmap["days"][number];

// the shades of a day with calls, from the least to the most; a day
// without any is the faintest wash
const levels = ["bg-chart-1/20", "bg-chart-1/40", "bg-chart-1/65", "bg-chart-1"];
const weekdays = ["周一", "", "周三", "", "周五", "", "周日"];

const parse = (s: string) => {
  const [y, m, d] = s.split("-").map(Number);
  return new Date(y, m - 1, d);
};
const key = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
const longDay = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long", day: "numeric", weekday: "short" });
const shortDay = new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric" });
const weekdayNames = ["一", "二", "三", "四", "五", "六", "日"];

// the runs of days with calls in cells, oldest first: the one reaching
// today (or yesterday, today not begun) and the longest
function streaks(cells: { day?: Day; future: boolean }[]) {
  const past = cells.filter((c) => !c.future);
  let longest = 0;
  let run = 0;
  for (const c of past) {
    run = c.day?.calls ? run + 1 : 0;
    longest = Math.max(longest, run);
  }
  let now = 0;
  const last = past.length - 1;
  for (let i = past[last]?.day?.calls ? last : last - 1; i >= 0 && past[i].day?.calls; i--) now++;
  return { now, longest };
}

// Highlights are the year at a glance beside its days, where the card
// has room for both: its busiest day, the mean of a day with calls, the
// runs of days in a row, and the weekdays' shares
function Highlights({ days, cells, valueOf, fmt, onDay }: { days: Day[]; cells: { day?: Day; future: boolean }[]; valueOf: (d: Day) => number; fmt: (v: number) => string; onDay: (day: string) => void }) {
  const active = days.filter((d) => d.calls > 0);
  const best = active.reduce<Day | null>((a, d) => (!a || valueOf(d) > valueOf(a) ? d : a), null);
  const mean = active.length ? active.reduce((a, d) => a + valueOf(d), 0) / active.length : 0;
  const { now, longest } = streaks(cells);
  const byWeekday = Array.from({ length: 7 }, () => 0);
  for (const d of active) byWeekday[(parse(d.date).getDay() + 6) % 7] += valueOf(d);
  const top = Math.max(...byWeekday);
  const item = "flex min-w-0 flex-col gap-0.5";
  const label = "text-2xs text-text-faint";
  const value = "truncate text-sm font-semibold tabular-nums";
  return (
    <div className="hidden min-w-[13rem] flex-1 flex-col justify-between gap-3 border-l border-hairline pl-6 @[78rem]:flex">
      <div className="grid grid-cols-2 gap-x-4 gap-y-3">
        <div className={item}>
          <span className={label}>最多的一天</span>
          {best ? (
            <button type="button" onClick={() => onDay(best.date)} className={cn(value, "w-fit max-w-full cursor-pointer text-left outline-none hover:text-primary focus-visible:text-primary")} title={`查看 ${longDay.format(parse(best.date))} 的请求`}>
              {fmt(valueOf(best))}
            </button>
          ) : <span className={value}>—</span>}
          <span className="truncate text-2xs text-muted-foreground">{best ? shortDay.format(parse(best.date)) : "还没有请求"}</span>
        </div>
        <div className={item}>
          <span className={label}>日均</span>
          <span className={value}>{active.length ? fmt(mean) : "—"}</span>
          <span className="truncate text-2xs text-muted-foreground">按有请求的 {formatInt(active.length)} 天</span>
        </div>
        <div className={item}>
          <span className={label}>连续使用</span>
          <span className={value}>{formatInt(now)} 天</span>
          <span className="truncate text-2xs text-muted-foreground">截至今天</span>
        </div>
        <div className={item}>
          <span className={label}>最长连续</span>
          <span className={value}>{formatInt(longest)} 天</span>
          <span className="truncate text-2xs text-muted-foreground">最近 53 周</span>
        </div>
      </div>
      <div className="flex flex-col gap-1">
        <span className={label}>按星期</span>
        <div className="grid h-9 grid-cols-7 items-end gap-1" role="img" aria-label={`按星期：${byWeekday.map((v, i) => `周${weekdayNames[i]} ${fmt(v)}`).join("，")}`}>
          {byWeekday.map((v, i) => (
            <span key={i} title={`周${weekdayNames[i]} · ${fmt(v)}`} className={cn("rounded-[2px]", !v ? "bg-foreground/[.06]" : v === top ? "bg-chart-1" : "bg-chart-1/45")} style={{ height: top ? `${Math.max(8, (v / top) * 100)}%` : "8%" }} />
          ))}
        </div>
        <div className="grid grid-cols-7 gap-1 text-center text-2xs text-text-faint" aria-hidden>
          {weekdayNames.map((w) => <span key={w}>{w}</span>)}
        </div>
      </div>
    </div>
  );
}

// a week's column at its least, 11px and the gap after it, and the
// weekday names' column with its gap
const weekMin = 14;
const names = 34;

// UsageHeatmap is every call of the last 53 weeks a day each, a week to
// a column from Monday; each day is shaded by its quarter among the days
// with calls. A day opens its requests. A card too narrow for the year
// shows its latest weeks, as many as fit, never scrolling sideways.
export function UsageHeatmap({ onDay }: { onDay: (day: string) => void }) {
  const money = useMoney();
  const [metric, setMetric] = useState<Metric>("tokens");
  const box = useRef<HTMLDivElement>(null);
  const [weeks, setWeeks] = useState(53);
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const fit = () => setWeeks(Math.max(8, Math.min(53, Math.floor((el.clientWidth - names + 3) / weekMin))));
    fit();
    const ro = new ResizeObserver(fit);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const q = useQuery({ queryKey: ["usage", "heatmap"], queryFn: ({ signal }) => getHeatmap({}, signal), refetchInterval: 60_000 });
  const h = q.data;
  const valueOf = (d: Day) => (metric === "tokens" ? d.tokens : metric === "calls" ? d.calls : d.cost);
  const fmt = (v: number) => (metric === "tokens" ? `${formatTokens(v)} token` : metric === "calls" ? `${formatInt(v)} 个请求` : money(v));

  const byDay = new Map((h?.days ?? []).map((d) => [d.date, d]));
  const from = h ? parse(h.from) : null;
  const to = h ? parse(h.to) : null;
  const cells: { date: string; day?: Day; future: boolean }[] = [];
  if (from && to) {
    for (let d = new Date(from); cells.length < 53 * 7; d.setDate(d.getDate() + 1)) {
      const k = key(d);
      cells.push({ date: k, day: byDay.get(k), future: d > to });
    }
  }
  // the quarters of the days with calls, by the metric
  const vals = (h?.days ?? []).map(valueOf).filter((v) => v > 0).sort((a, b) => a - b);
  const q1 = vals[Math.floor(vals.length * 0.25)] ?? 0;
  const q2 = vals[Math.floor(vals.length * 0.5)] ?? 0;
  const q3 = vals[Math.floor(vals.length * 0.75)] ?? 0;
  const level = (v: number) => (v <= q1 ? 0 : v <= q2 ? 1 : v <= q3 ? 2 : 3);
  // the weeks shown, the latest
  const shown = cells.slice((53 - weeks) * 7);
  // a month's name over the week its first day falls in
  const months = Array.from({ length: weeks }, (_, w) => {
    const first = shown.slice(w * 7, w * 7 + 7).find((c) => c.date.endsWith("-01"));
    return first ? `${Number(first.date.slice(5, 7))}月` : "";
  });
  const active = shown.flatMap((c) => (c.day && c.day.calls > 0 ? [c.day] : []));
  const sum = active.reduce((a, d) => a + valueOf(d), 0);

  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 flex-wrap items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="text-sm font-semibold">用量热力图</span>
        <span className="text-2xs text-text-faint tabular-nums">{h ? `最近 ${weeks} 周 · ${formatInt(active.length)} 天有请求 · 共 ${fmt(sum)}` : `最近 ${weeks} 周`}</span>
        <span className="flex-1" />
        <Segmented label="热力图指标" size="sm" value={metric} onChange={setMetric} items={metricItems} />
      </div>
      {/* the days at their full size, centred; beside them, where the
          card has room for both, the year's highlights */}
      <div className="flex justify-center gap-6 px-3.5 pt-3 pb-3">
        {/* its full width first (15px days); narrower only where nothing
            sits beside it, down to 11px days, then fewer weeks */}
        <div ref={box} className="flex min-w-0 flex-[0_1_985px] flex-col">
        <div className="grid grid-cols-[28px_minmax(0,1fr)] gap-x-1.5">
          <span />
          <div className="grid gap-[3px] text-2xs text-text-faint" style={{ gridTemplateColumns: `repeat(${weeks},minmax(11px,15px))` }} aria-hidden>
            {months.map((m, i) => <span key={i} className="overflow-visible whitespace-nowrap">{m}</span>)}
          </div>
          <div className="grid grid-rows-7 gap-[3px] text-2xs text-text-faint" aria-hidden>
            {weekdays.map((d, i) => <span key={i} className="flex items-center leading-none">{d}</span>)}
          </div>
          <div className="grid grid-flow-col grid-rows-7 gap-[3px]" style={{ gridTemplateColumns: `repeat(${weeks},minmax(11px,15px))` }} role="img" aria-label={`最近 ${weeks} 周每天的用量`}>
            {shown.map((c) => {
              const v = c.day ? valueOf(c.day) : 0;
              return (
                <button
                  key={c.date}
                  type="button"
                  tabIndex={-1}
                  disabled={c.future}
                  onClick={v > 0 ? () => onDay(c.date) : undefined}
                  title={c.future ? undefined : `${longDay.format(parse(c.date))}\n${c.day ? `${fmt(v)} · ${formatInt(c.day.calls)} 个请求` : "没有请求"}`}
                  className={cn("aspect-square rounded-[3px]", c.future ? "invisible" : v > 0 ? cn(levels[level(v)], "cursor-pointer hover:ring-1 hover:ring-foreground/40") : "bg-foreground/[.06]")}
                />
              );
            })}
          </div>
        </div>
        <div className="mt-2 flex items-center justify-end gap-1 text-2xs text-text-faint" aria-hidden>
          少
          <i className="size-2.5 rounded-[2px] bg-foreground/[.06]" />
          {levels.map((l) => <i key={l} className={cn("size-2.5 rounded-[2px]", l)} />)}
          多
        </div>
        </div>
        <Highlights days={h?.days ?? []} cells={cells} valueOf={valueOf} fmt={fmt} onDay={onDay} />
      </div>
    </section>
  );
}
