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

// Highlights are the year at a glance on the legend's line under the days:
// its busiest day (opening it), the mean of a day with calls, and the run
// of days in a row to today beside the longest. A year without calls says
// none of them; a narrow card gives up the runs, then the mean, then the
// busiest day's date (its value keeps it on hover).
function Highlights({ days, cells, valueOf, fmt, onDay }: { days: Day[]; cells: { day?: Day; future: boolean }[]; valueOf: (d: Day) => number; fmt: (v: number) => string; onDay: (day: string) => void }) {
  const active = days.filter((d) => d.calls > 0);
  if (!active.length) return null;
  const best = active.reduce((a, d) => (valueOf(d) > valueOf(a) ? d : a));
  const mean = active.reduce((a, d) => a + valueOf(d), 0) / active.length;
  const { now, longest } = streaks(cells);
  const label = "text-text-faint";
  const value = "font-medium text-foreground tabular-nums";
  return (
    <>
      <span className="flex min-w-0 items-baseline gap-1.5 whitespace-nowrap">
        <span className={label}>最多的一天</span>
        <button type="button" onClick={() => onDay(best.date)} className={cn(value, "cursor-pointer outline-none hover:text-primary focus-visible:text-primary")} title={`查看 ${longDay.format(parse(best.date))} 的请求`}>
          {fmt(valueOf(best))}
        </button>
        <span className="hidden text-muted-foreground @md:inline">{shortDay.format(parse(best.date))}</span>
      </span>
      <span className="hidden items-baseline gap-1.5 whitespace-nowrap @lg:flex" title={`按有请求的 ${formatInt(active.length)} 天`}>
        <span className={label}>日均</span>
        <span className={value}>{fmt(mean)}</span>
      </span>
      <span className="hidden items-baseline gap-1.5 whitespace-nowrap @2xl:flex">
        <span className={label}>连续使用</span>
        <span className={value}>{formatInt(now)} 天</span>
        <span className="text-muted-foreground">最长 {formatInt(longest)} 天</span>
      </span>
    </>
  );
}

// a week's column at its least, 11px and the gap after it, a day at its
// largest, and the weekday names' column with its gap
const weekMin = 14;
const dayMax = 28;
const names = 34;

// UsageHeatmap is every call of the last 53 weeks a day each, a week to
// a column from Monday; each day is shaded by its quarter among the days
// with calls. A day opens its requests. Its days, square, fill the card's
// width up to dayMax, then stand centred; a card too narrow for the year
// at 11px shows its latest weeks, as many as fit, never scrolling
// sideways. Under them, on the legend's line, the year's highlights.
export function UsageHeatmap({ onDay }: { onDay: (day: string) => void }) {
  const money = useMoney();
  const [metric, setMetric] = useState<Metric>("tokens");
  const box = useRef<HTMLDivElement>(null);
  const [weeks, setWeeks] = useState(53);
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    // its padding (px-3.5) is no room for the days
    const fit = () => setWeeks(Math.max(8, Math.min(53, Math.floor((el.clientWidth - 28 - names + 3) / weekMin))));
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
      {/* the days across the card's width, as large as that makes them up
          to dayMax, centred past it; under them one line of the year's
          highlights and the legend */}
      <div ref={box} className="px-3.5 pt-3 pb-2.5">
        <div className="mx-auto flex min-w-0 flex-col" style={{ maxWidth: names - 3 + weeks * (dayMax + 3) }}>
          <div className="grid grid-cols-[28px_minmax(0,1fr)] gap-x-1.5">
            <span />
            <div className="grid gap-[3px] text-2xs text-text-faint" style={{ gridTemplateColumns: `repeat(${weeks},minmax(11px,1fr))` }} aria-hidden>
              {months.map((m, i) => <span key={i} className="overflow-visible whitespace-nowrap">{m}</span>)}
            </div>
            <div className="grid grid-rows-7 gap-[3px] text-2xs text-text-faint" aria-hidden>
              {weekdays.map((d, i) => <span key={i} className="flex items-center leading-none">{d}</span>)}
            </div>
            <div className="grid grid-flow-col grid-rows-7 gap-[3px]" style={{ gridTemplateColumns: `repeat(${weeks},minmax(11px,1fr))` }} role="img" aria-label={`最近 ${weeks} 周每天的用量`}>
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
          <div className="mt-2.5 ml-[34px] flex min-h-5 items-center gap-x-5 border-t border-hairline pt-2.5 text-sub">
            <Highlights days={h?.days ?? []} cells={cells} valueOf={valueOf} fmt={fmt} onDay={onDay} />
            <span className="ml-auto flex shrink-0 items-center gap-1 text-2xs text-text-faint" aria-hidden>
              少
              <i className="size-2.5 rounded-[2px] bg-foreground/[.06]" />
              {levels.map((l) => <i key={l} className={cn("size-2.5 rounded-[2px]", l)} />)}
              多
            </span>
          </div>
        </div>
      </div>
    </section>
  );
}
