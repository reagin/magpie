import { useState } from "react";
import type { MCPActivity, MCPPeriod } from "@/api/mcp.api";
import { Readout } from "@/components/readout";
import { Segmented } from "@/components/segmented";
import { chartTones, StackChart, type ChartBucket } from "@/components/stack-chart";
import { bucketTick, bucketTitle } from "@/utils/buckets";
import { formatAgo, formatInt, formatMs, formatPct } from "@/utils/format";

export const mcpPeriods: { value: MCPPeriod; label: string }[] = [
  { value: "24h", label: "24 小时" },
  { value: "7d", label: "7 天" },
  { value: "30d", label: "30 天" },
];

type Rank = "tools" | "servers" | "agents";
type Row = { name: string; sub?: string; calls: number; failed: number };

// how this period's calls compare with the one as long before it
function versus(now: number, before: number): string {
  if (!before) return now ? "上一段没有调用" : "还没有调用";
  const d = (now - before) / before;
  return `比上一段${d >= 0 ? "多" : "少"} ${formatPct(Math.abs(d))}`;
}

// MCPActivityCard is how the tool calls through magpie went over a
// period: their figures, the calls a bucket split into answered and
// failed, beside a ranking of tools, servers or agents. A server an agent
// runs from its own config is called without magpie, so has none here.
export function MCPActivityCard({ a, period, onPeriod }: { a: MCPActivity; period: MCPPeriod; onPeriod: (p: MCPPeriod) => void }) {
  const [rank, setRank] = useState<Rank>("tools");
  const rate = a.calls ? a.failed / a.calls : 0;
  const buckets: ChartBucket[] = a.starts.map((t, i) => ({
    key: t,
    tick: bucketTick(t, a.bucket),
    title: bucketTitle(t, a.bucket),
    vals: [Math.max(0, (a.series[i] ?? 0) - (a.failed_series[i] ?? 0)), a.failed_series[i] ?? 0],
  }));
  const rows: Row[] =
    rank === "servers"
      ? a.servers.map((s) => ({ name: s.name, calls: s.calls, failed: s.failed }))
      : rank === "agents"
        ? a.agents.map((x) => ({ name: x.agent || "未知", calls: x.calls, failed: x.failed }))
        : a.servers.flatMap((s) => s.tools.map((t) => ({ name: t.name, sub: s.name, calls: t.calls, failed: t.failed }))).sort((x, y) => y.calls - x.calls);
  const top = Math.max(1, ...rows.map((r) => r.calls));
  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="shrink-0 text-sm font-semibold whitespace-nowrap">工具调用</span>
        <span className="truncate text-2xs text-text-faint max-sm:hidden">经 MCP router 与 magpie 自带服务器的调用</span>
        <span className="flex-1" />
        <Segmented label="时间范围" size="sm" value={period} onChange={onPeriod} items={mcpPeriods} />
      </div>
      <div className="grid grid-cols-2 gap-px border-b border-hairline bg-hairline *:bg-card @xl:grid-cols-3 @5xl:grid-cols-5">
        <Readout value={formatInt(a.calls)} label="调用" sub={versus(a.calls, a.prev_calls)} />
        <Readout value={a.calls ? formatPct(rate) : null} label="失败率" tone={rate >= 0.1 ? "bad" : rate > 0 ? "warn" : undefined} sub={a.failed ? `${formatInt(a.failed)} 次失败` : "没有失败"} />
        <Readout value={a.calls ? formatMs(a.p50) : null} label="耗时中位数" sub="一次调用从发出到返回" />
        <Readout value={a.calls ? formatMs(a.p95) : null} label="P95 耗时" sub="95% 的调用不超过" />
        <Readout value={a.last ? formatAgo(a.last) : null} label="最近调用" sub={a.servers[0] ? `最多：${a.servers[0].name}` : "还没有"} className="@max-xl:col-span-2" />
      </div>
      <div className="grid grid-cols-1 @3xl:grid-cols-[minmax(0,1fr)_300px]">
        <StackChart
          buckets={buckets}
          series={[{ name: "成功", ...chartTones[0] }, { name: "失败", ...chartTones[3] }]}
          fmt={(v) => (v === null ? "—" : `${formatInt(v)} 次`)}
          axis={(v) => formatInt(v)}
          label="每段时间的工具调用"
          className="min-w-0 px-3.5 pt-3 pb-3"
        />
        <div className="flex min-w-0 flex-col border-hairline @max-3xl:border-t @3xl:border-l">
          <div className="flex h-10 items-center px-3.5">
            <Segmented label="排名" size="sm" value={rank} onChange={setRank} items={[{ value: "tools", label: "工具" }, { value: "servers", label: "服务器" }, { value: "agents", label: "Agent" }]} />
          </div>
          <div className="max-h-[236px] overflow-y-auto pb-1.5">
            {rows.length === 0 ? (
              <div className="px-3.5 py-6 text-center text-xs text-text-faint">还没有调用</div>
            ) : (
              rows.map((r) => (
                <div key={`${r.sub ?? ""}/${r.name}`} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 px-3.5 py-1.5 text-xs" title={r.sub ? `${r.sub} · ${r.name}` : r.name}>
                  <span className="flex min-w-0 items-baseline gap-1.5">
                    <span className="truncate font-mono">{r.name}</span>
                    {r.sub && <span className="shrink-0 truncate text-2xs text-text-faint">{r.sub}</span>}
                  </span>
                  <span className="tabular-nums">
                    {formatInt(r.calls)} 次{r.failed ? <span className="ml-1.5 text-destructive">{formatInt(r.failed)} 失败</span> : null}
                  </span>
                  <span className="col-span-2 flex h-1 overflow-hidden rounded-full bg-foreground/[.06]">
                    <i className="block h-full bg-chart-1" style={{ width: `${((r.calls - r.failed) / top) * 100}%` }} />
                    <i className="block h-full bg-chart-4" style={{ width: `${(r.failed / top) * 100}%` }} />
                  </span>
                </div>
              ))
            )}
          </div>
        </div>
      </div>
    </section>
  );
}

// MCPFailures is the period's failed calls, one line a tool and message,
// the one failed last first: its server and tool, how many times, when
// last and by whom, and the message whole on hover.
export function MCPFailures({ failures }: { failures: MCPActivity["failures"] }) {
  if (!failures.length) return null;
  return (
    <section className="flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="shrink-0 text-sm font-semibold whitespace-nowrap">失败的调用</span>
        <span className="truncate text-2xs text-text-faint">同一工具同一原因合为一行，最近的在前</span>
      </div>
      <div className="max-h-[264px] divide-y divide-hairline overflow-y-auto">
        {failures.map((f, i) => (
          <div key={i} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 px-3.5 py-2">
            <div className="min-w-0">
              <div className="flex min-w-0 items-baseline gap-1.5 text-sm">
                <span className="truncate font-mono">{f.tool}</span>
                <span className="shrink-0 text-2xs text-text-faint">{f.server}</span>
              </div>
              <div className="mt-0.5 truncate text-sub text-destructive" title={f.error}>{f.error}</div>
            </div>
            <div className="text-right text-xs tabular-nums">
              <div>{formatInt(f.count)} 次</div>
              <div className="text-sub text-text-faint">{formatAgo(f.t)}{f.calls[0]?.agent ? ` · ${f.calls[0].agent}` : ""}</div>
            </div>
          </div>
        ))}
      </div>
    </section>
  );
}
