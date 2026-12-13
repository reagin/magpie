import { useState } from "react";
import type { Count, MaskingSummary } from "@/api/masking.api";
import { Readout } from "@/components/readout";
import { Segmented } from "@/components/segmented";
import { chartTones, StackChart, type ChartBucket } from "@/components/stack-chart";
import { cn } from "cn";
import { formatInt, formatPct } from "@/utils/format";
import { kindName } from "@/utils/mask-kinds";
import { toneOf } from "./kinds";

type Rank = "kinds" | "agents" | "providers";
const date = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" });
const parse = (d: string) => {
  const [y, m, n] = d.split("-").map(Number);
  return new Date(y, m - 1, n);
};

// MaskingFigures is what masking did over the 30 days at a glance: the
// requests and values it masked, how many differed, the requests it held
// back, how much of what it masked was put back in the replies, and the
// kind it masked most.
export function MaskingFigures({ s }: { s: MaskingSummary }) {
  const back = (s.putBack ?? 0) + (s.notPutBack ?? 0);
  const top = s.kinds[0];
  return (
    <div className="@container overflow-hidden rounded-card border bg-card">
      <div className="grid grid-cols-2 gap-px bg-hairline *:bg-card @xl:grid-cols-3 @5xl:grid-cols-6">
        <Readout value={formatInt(s.requests)} label="脱敏的请求" sub="30 天内" />
        <Readout value={formatInt(s.n)} label="替换的值" sub="每处都计" />
        <Readout value={formatInt(s.distinct)} label="不同的值" sub={s.distinct ? `平均每个出现 ${(s.n / s.distinct).toFixed(1)} 处` : "还没有"} />
        <Readout value={formatInt(s.blocked ?? 0)} label="已拦截" tone={s.blocked ? "bad" : undefined} sub={s.blocked ? "这些请求没有发给厂商" : "没有拦下请求"} />
        <Readout value={back ? formatPct((s.putBack ?? 0) / back) : null} label="回复中换回" meter={back ? (s.putBack ?? 0) / back : null} sub={back ? `${formatInt(s.putBack ?? 0)} / ${formatInt(back)} 处` : "回复里还没有出现占位符"} />
        <Readout value={top ? kindName(top.name) : null} label="最多的类型" sub={top ? `${formatInt(top.n)} 处 · ${formatInt(top.distinct)} 个不同的值` : "还没有"} />
      </div>
    </div>
  );
}

// a ranking's rows: a dot in the kind's colour where it has one, the
// name, a bar against the largest and the places; picked when it filters
function Ranking({ rows, kinds, name, picked, onPick }: { rows: Count[]; kinds?: Count[]; name: (n: string) => string; picked?: string; onPick?: (n: string) => void }) {
  const top = Math.max(1, ...rows.map((r) => r.n));
  if (!rows.length) return <div className="px-3.5 py-6 text-center text-xs text-text-faint">还没有</div>;
  return (
    <>
      {rows.map((r) => {
        const body = (
          <>
            <span className="flex min-w-0 items-center gap-2">
              {kinds && <i className={cn("size-1.5 shrink-0 rounded-full", toneOf(r.name, kinds))} aria-hidden />}
              <span className="truncate">{name(r.name)}</span>
            </span>
            <span className="tabular-nums">{formatInt(r.n)} 处</span>
            <span className="col-span-2 h-1 overflow-hidden rounded-full bg-foreground/[.06]">
              <i className={cn("block h-full rounded-full", kinds ? toneOf(r.name, kinds) : "bg-chart-1")} style={{ width: `${(r.n / top) * 100}%` }} />
            </span>
          </>
        );
        const grid = "grid w-full grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 px-3.5 py-1.5 text-left text-xs";
        return onPick ? (
          <button
            key={r.name}
            type="button"
            aria-pressed={picked === r.name}
            title={picked === r.name ? "再点一下取消筛选" : `只看 ${name(r.name)} 的请求`}
            onClick={() => onPick(picked === r.name ? "" : r.name)}
            className={cn(grid, "cursor-pointer outline-none hover:bg-surface-2 focus-visible:bg-surface-2", picked === r.name && "bg-primary-soft hover:bg-primary-soft")}
          >
            {body}
          </button>
        ) : (
          <div key={r.name} className={grid} title={`${formatInt(r.distinct)} 个不同的值`}>{body}</div>
        );
      })}
    </>
  );
}

// MaskingTrend is the places masked each day of the 30, with the
// requests and different values on hover, beside a ranking by kind, by
// agent or by provider; an agent or a provider picked filters the list
// below.
export function MaskingTrend({ s, agent, provider, onAgent, onProvider }: { s: MaskingSummary; agent: string; provider: string; onAgent: (a: string) => void; onProvider: (p: string) => void }) {
  const [rank, setRank] = useState<Rank>("kinds");
  const first = s.days.findIndex((d) => d.n > 0);
  // from the first day masking did anything, at least a week
  const days = s.days.slice(Math.max(0, Math.min(first < 0 ? s.days.length : first, s.days.length - 7)));
  const buckets: ChartBucket[] = days.map((d) => ({
    key: d.day,
    tick: date.format(parse(d.day)),
    title: date.format(parse(d.day)),
    vals: [d.n],
    foot: `${formatInt(d.requests)} 个请求 · ${formatInt(d.distinct)} 个不同的值`,
  }));
  const ranks = [
    { value: "kinds" as const, label: "类型" },
    ...(s.agents.length ? [{ value: "agents" as const, label: "Agent" }] : []),
    ...(s.providers.length ? [{ value: "providers" as const, label: "供应商" }] : []),
  ];
  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="shrink-0 text-sm font-semibold whitespace-nowrap">每天替换的值</span>
        <span className="truncate text-2xs text-text-faint max-sm:hidden">每处都计，悬停看请求数与不同的值</span>
      </div>
      <div className="grid grid-cols-1 @3xl:grid-cols-[minmax(0,1fr)_280px]">
        <StackChart buckets={buckets} series={[{ name: "替换的值", ...chartTones[0] }]} fmt={(v) => (v === null ? "—" : `${formatInt(v)} 处`)} axis={(v) => formatInt(v)} label="每天替换的值" className="min-w-0 px-3.5 pt-3 pb-3" />
        <div className="flex min-w-0 flex-col border-hairline @max-3xl:border-t @3xl:border-l">
          <div className="flex h-10 items-center px-3.5">
            {ranks.length > 1 ? <Segmented label="排名" size="sm" value={rank} onChange={setRank} items={ranks} /> : <span className="text-2xs font-semibold tracking-[.05em] text-muted-foreground">按类型</span>}
          </div>
          <div className="max-h-[236px] overflow-y-auto pb-1.5">
            {rank === "kinds" ? (
              <Ranking rows={s.kinds} kinds={s.kinds} name={kindName} />
            ) : rank === "agents" ? (
              <Ranking rows={s.agents} name={(n) => n} picked={agent} onPick={onAgent} />
            ) : (
              <Ranking rows={s.providers} name={(n) => n} picked={provider} onPick={onProvider} />
            )}
          </div>
        </div>
      </div>
    </section>
  );
}
