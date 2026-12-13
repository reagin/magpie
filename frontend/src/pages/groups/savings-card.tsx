import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { getSaved } from "@/api/groups.api";
import { Segmented } from "@/components/segmented";
import { chartTones, StackChart, type ChartBucket } from "@/components/stack-chart";
import { useMoney } from "@/hooks/use-money";
import { formatInt, formatPct } from "@/utils/format";

type Period = "7d" | "30d" | "all";
const periods: { value: Period; label: string }[] = [
  { value: "7d", label: "7 天" },
  { value: "30d", label: "30 天" },
  { value: "all", label: "全部" },
];
const date = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" });
const parse = (d: string) => {
  const [y, m, n] = d.split("-").map(Number);
  return new Date(y, m - 1, n);
};

// SavingsCard is what routing among the groups' members saved over a
// period: what their calls cost beside what the same calls would have
// cost on each group's priciest member, the two as stacked bars a day,
// and the groups ranked by what they saved. None until a group has a
// priced call.
export function SavingsCard() {
  const money = useMoney();
  const [period, setPeriod] = useState<Period>("30d");
  const q = useQuery({ queryKey: ["groups", "saved", period], queryFn: ({ signal }) => getSaved(period, signal), refetchInterval: 60_000 });
  const s = q.data;
  if (!s?.calls) return null;
  const saved = Math.max(0, s.alone - s.cost);
  const share = s.alone ? saved / s.alone : 0;
  const series = [
    { name: "实际花费", ...chartTones[0] },
    { name: "省下", ...chartTones[2] },
  ];
  const buckets: ChartBucket[] = s.days.map((d) => ({
    key: d.day,
    tick: date.format(parse(d.day)),
    title: date.format(parse(d.day)),
    vals: [d.cost, Math.max(0, d.alone - d.cost)],
    foot: d.alone ? `若都用最贵的成员：${money(d.alone)}` : undefined,
  }));
  const top = Math.max(0, ...s.groups.map((g) => g.alone - g.cost));
  return (
    <section className="@container flex shrink-0 flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="shrink-0 text-sm font-semibold whitespace-nowrap">路由省下的钱</span>
        <span className="truncate text-2xs text-text-faint max-sm:hidden">按标价，与每组最贵的成员相比</span>
        <span className="flex-1" />
        <Segmented label="时间范围" size="sm" value={period} onChange={setPeriod} items={periods} />
      </div>
      <div className="grid grid-cols-1 @3xl:grid-cols-[minmax(0,1fr)_280px]">
        <div className="flex min-w-0 flex-col">
          <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-4 pt-3.5">
            <span className="text-2xl font-semibold tabular-nums">{money(saved)}</span>
            <span className="text-xs text-muted-foreground tabular-nums">
              省了 {formatPct(share)} · 实际花费 {money(s.cost)} · 若都用最贵的成员 {money(s.alone)} · {formatInt(s.calls)} 次调用{s.unpriced ? ` · ${formatInt(s.unpriced)} 次未计价` : ""}
            </span>
            <span className="ml-auto flex items-center gap-3 text-2xs text-muted-foreground" aria-hidden>
              {series.map((x) => (
                <span key={x.name} className="flex items-center gap-1.5"><i className={`size-2 rounded-[2px] ${x.fill}`} />{x.name}</span>
              ))}
            </span>
          </div>
          <StackChart buckets={buckets} series={series} fmt={(v) => (v === null ? "—" : money(v))} label="每天的实际花费与省下" className="px-3.5 pt-3 pb-3" />
        </div>
        <div className="flex min-w-0 flex-col border-hairline @max-3xl:border-t @3xl:border-l">
          <div className="flex h-9 items-center px-3.5 text-2xs font-semibold tracking-[.05em] text-muted-foreground">各组省下</div>
          <div className="max-h-[236px] overflow-y-auto pb-1.5">
            {s.groups.map((g) => {
              const v = Math.max(0, g.alone - g.cost);
              return (
                <div key={g.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 px-3.5 py-1.5 text-xs" title={`实际 ${money(g.cost)} · 都用 ${g.member} 则 ${money(g.alone)} · ${formatInt(g.calls)} 次调用`}>
                  <span className="truncate">{g.name || g.id}</span>
                  <span className="font-medium tabular-nums">{money(v)}</span>
                  <span className="h-1 overflow-hidden rounded-full bg-foreground/[.06]"><i className="block h-full rounded-full bg-chart-3" style={{ width: `${top ? (v / top) * 100 : 0}%` }} /></span>
                  <span className="text-2xs text-text-faint tabular-nums">{g.alone ? formatPct(v / g.alone) : ""}</span>
                </div>
              );
            })}
          </div>
        </div>
      </div>
    </section>
  );
}
