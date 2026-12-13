import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { getHeatmap, type Heatmap, type LedgerFilter } from "@/api/usage.api";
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

// UsageHeatmap is the last 53 weeks a day each, of the requests the
// page's filter keeps (its day aside), a week to a column from Monday;
// each day is shaded by its quarter among the days with calls. A day
// opens its requests.
export function UsageHeatmap({ filter, onDay }: { filter: LedgerFilter; onDay: (day: string) => void }) {
  const money = useMoney();
  const [metric, setMetric] = useState<Metric>("tokens");
  const q = useQuery({ queryKey: ["usage", "heatmap", filter], queryFn: ({ signal }) => getHeatmap(filter, signal), refetchInterval: 60_000 });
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
  // a month's name over the week its first day falls in
  const months = Array.from({ length: 53 }, (_, w) => {
    const first = cells.slice(w * 7, w * 7 + 7).find((c) => c.date.endsWith("-01"));
    return first ? `${Number(first.date.slice(5, 7))}月` : "";
  });
  const active = h?.days.filter((d) => d.calls > 0) ?? [];
  const sum = active.reduce((a, d) => a + valueOf(d), 0);

  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 flex-wrap items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="text-sm font-semibold">用量热力图</span>
        <span className="text-2xs text-text-faint tabular-nums">{h ? `最近 53 周 · ${formatInt(active.length)} 天有请求 · 共 ${fmt(sum)}` : "最近 53 周"}</span>
        <span className="flex-1" />
        <Segmented label="热力图指标" size="sm" value={metric} onChange={setMetric} items={metricItems} />
      </div>
      <div className="overflow-x-auto px-3.5 pt-3 pb-3">
        <div className="mx-auto grid w-max min-w-full grid-cols-[28px_minmax(0,1fr)] gap-x-1.5">
          <span />
          <div className="grid grid-cols-[repeat(53,minmax(11px,15px))] gap-[3px] text-2xs text-text-faint" aria-hidden>
            {months.map((m, i) => <span key={i} className="overflow-visible whitespace-nowrap">{m}</span>)}
          </div>
          <div className="grid grid-rows-7 gap-[3px] text-2xs text-text-faint" aria-hidden>
            {weekdays.map((d, i) => <span key={i} className="flex items-center leading-none">{d}</span>)}
          </div>
          <div className="grid grid-flow-col grid-cols-[repeat(53,minmax(11px,15px))] grid-rows-7 gap-[3px]" role="img" aria-label="最近 53 周每天的用量">
            {cells.map((c) => {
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
    </section>
  );
}
