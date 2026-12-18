import { useState } from "react";
import { Wrench } from "lucide-react";
import type { MCPActivity, MCPPeriod, MCPStats } from "@/api/mcp.api";
import { Readout } from "@/components/readout";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { chartTones, StackChart, type ChartBucket } from "@/components/stack-chart";
import { bucketTick, bucketTitle } from "@/utils/buckets";
import { formatAgo, formatInt, formatMs, formatPct } from "@/utils/format";
import { cn } from "cn";

export const mcpPeriods: { value: MCPPeriod; label: string }[] = [
  { value: "24h", label: "24 小时" },
  { value: "7d", label: "7 天" },
  { value: "30d", label: "30 天" },
];

type Rank = "tools" | "servers" | "agents";
type Row = MCPStats & { key: string; name: string; sub?: string };

// how this period's calls compare with the one as long before it
function versus(now: number, before: number): string {
  if (!before) return now ? "上一段没有调用" : "还没有调用";
  const d = (now - before) / before;
  return `比上一段${d >= 0 ? "多" : "少"} ${formatPct(Math.abs(d))}`;
}

// the calls that didn't work: those that failed, and those whose input
// their tool turned away
function misses(failed: number, rejected: number): string {
  const said = failed ? `${formatInt(failed)} 次失败` : "没有失败";
  return rejected ? `${said} · ${formatInt(rejected)} 次输入被拒` : said;
}

// MCPActivityCard is how the tool calls through magpie went over a
// period, the MCP page's last card: their figures, the calls a bucket
// split into answered, turned away and failed, beside a ranking of tools,
// servers or agents with each one's median time, then the calls that
// didn't work, a line a tool and message. A call whose input its tool
// turned away (an argument, a file, a tool there is not) is the agent's
// to mend and counts apart from a failure. A server an agent runs from
// its own config is called without magpie, so has none here. The card is
// there from the first paint, its period with it: before its figures come
// it holds their place loading, or says why they didn't; a later read that
// fails keeps the figures it has, marked as not current.
export function MCPActivityCard({ a, error, period, onPeriod }: { a?: MCPActivity; error?: unknown; period: MCPPeriod; onPeriod: (p: MCPPeriod) => void }) {
  const [rank, setRank] = useState<Rank>("tools");
  const head = (
    <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
      <span className="shrink-0 text-sm font-semibold whitespace-nowrap" title="经 MCP router 与 magpie 自带服务器的调用；Agent 按自己的配置直接连接的服务器不经过 magpie，不在其中">工具调用</span>
      {a?.last && <span className="truncate text-2xs text-text-faint">最近一次 {formatAgo(a.last)}</span>}
      {a && error ? <span className="shrink-0 text-2xs whitespace-nowrap text-warning" title={error instanceof Error ? error.message : String(error)}>未能刷新</span> : null}
      <span className="flex-1" />
      <Segmented label="时间范围" size="sm" value={period} onChange={onPeriod} items={mcpPeriods} />
    </div>
  );
  if (!a) {
    return (
      <section className="flex flex-col overflow-hidden rounded-card border bg-card">
        {head}
        <div className="flex min-h-72 flex-col">{error ? <RegionError title="读取工具调用失败" error={error} /> : <RegionLoading />}</div>
      </section>
    );
  }
  const rate = a.calls ? a.failed / a.calls : 0;
  const buckets: ChartBucket[] = a.starts.map((t, i) => {
    const failed = a.failed_series[i] ?? 0;
    const rejected = a.rejected_series[i] ?? 0;
    return { key: t, tick: bucketTick(t, a.bucket), title: bucketTitle(t, a.bucket), vals: [Math.max(0, (a.series[i] ?? 0) - failed - rejected), rejected, failed] };
  });
  const rows: Row[] =
    rank === "servers"
      ? a.servers.map((s) => ({ ...s, key: s.name }))
      : rank === "agents"
        ? a.agents.map((x) => ({ ...x, key: x.agent, name: x.agent || "未知" }))
        : a.servers.flatMap((s) => s.tools.map((t) => ({ ...t, key: `${s.name}/${t.name}`, sub: s.name }))).sort((x, y) => y.calls - x.calls || x.name.localeCompare(y.name));
  const top = Math.max(1, ...rows.map((r) => r.calls));
  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      {head}
      <div className="grid grid-cols-2 gap-px border-b border-hairline bg-hairline *:bg-card @3xl:grid-cols-4">
        <Readout value={formatInt(a.calls)} label="调用" sub={versus(a.calls, a.prev_calls)} />
        <Readout
          value={a.calls ? formatPct(rate) : null}
          label="失败率"
          hint="失败的调用占全部调用的比例；输入被拒的调用（参数、文件或工具名不对，要 Agent 改正后再调）另计，不算失败"
          tone={rate >= 0.1 ? "bad" : rate > 0 ? "warn" : undefined}
          sub={misses(a.failed, a.rejected)}
        />
        <Readout value={a.calls ? formatMs(a.p50) : null} label="耗时中位数" hint="一次调用从发出到返回的时间，一半的调用不超过它" />
        <Readout value={a.calls ? formatMs(a.p95) : null} label="P95 耗时" hint="95% 的调用不超过它；调用少时接近最慢的一次" />
      </div>
      <div className={cn("grid grid-cols-1", a.calls > 0 && "@3xl:grid-cols-[minmax(0,1fr)_340px]")}>
        <StackChart
          buckets={buckets}
          series={[{ name: "成功", ...chartTones[0] }, { name: "输入被拒", ...chartTones[1] }, { name: "失败", ...chartTones[3] }]}
          fmt={(v) => (v === null ? "—" : `${formatInt(v)} 次`)}
          axis={(v) => formatInt(v)}
          label="每段时间的工具调用"
          empty={<RegionEmpty icon={Wrench} title="这段时间没有调用" />}
          className="min-w-0 px-3.5 pt-3 pb-3"
        />
        {/* the ranking, its own median time a row in a column of its own;
            with no call there is nothing to rank, and the chart's empty
            state takes the width */}
        {a.calls > 0 && (
          <div className="flex min-w-0 flex-col border-hairline @max-3xl:border-t @3xl:border-l">
            <div className="flex h-10 items-center gap-2 px-3.5">
              <Segmented label="排名" size="sm" value={rank} onChange={setRank} items={[{ value: "tools", label: "工具" }, { value: "servers", label: "服务器" }, { value: "agents", label: "Agent" }]} />
              <span className="ml-auto text-2xs text-text-faint">耗时中位数</span>
            </div>
            <div className="max-h-[236px] overflow-y-auto pb-1.5">
              {rows.map((r) => (
                <div key={r.key} className="grid grid-cols-[minmax(0,1fr)_auto_3.5rem] items-center gap-x-2 gap-y-1 px-3.5 py-1.5 text-xs" title={r.sub ? `${r.sub} · ${r.name}` : r.name}>
                  {/* the server's name gives way before the tool's */}
                  <span className="flex min-w-0 items-baseline gap-1.5">
                    <span className="max-w-full shrink-0 truncate font-mono">{r.name}</span>
                    {r.sub && <span className="min-w-0 truncate text-2xs text-text-faint">{r.sub}</span>}
                  </span>
                  <span className="whitespace-nowrap tabular-nums">
                    {formatInt(r.calls)} 次
                    {r.failed ? <span className="ml-1.5 text-destructive">{formatInt(r.failed)} 失败</span> : null}
                    {r.rejected ? <span className="ml-1.5 text-warning">{formatInt(r.rejected)} 被拒</span> : null}
                  </span>
                  <span className="text-right text-muted-foreground tabular-nums">{formatMs(r.p50)}</span>
                  <span className="col-span-3 flex h-1 overflow-hidden rounded-full bg-foreground/[.06]">
                    <i className="block h-full bg-chart-1" style={{ width: `${((r.calls - r.failed - r.rejected) / top) * 100}%` }} />
                    <i className="block h-full bg-chart-2" style={{ width: `${(r.rejected / top) * 100}%` }} />
                    <i className="block h-full bg-chart-4" style={{ width: `${(r.failed / top) * 100}%` }} />
                  </span>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
      {/* the calls that didn't work, a line a tool and message, the one
          met last first: what kind, how many times, when last and by
          whom, and the message whole on hover */}
      {a.failures.length > 0 && (
        <div className="border-t border-hairline">
          <div className="flex h-9 items-center px-3.5 text-2xs font-semibold tracking-[.05em] text-muted-foreground" title="同一工具同一原因合为一行，最近的在前">出错的调用</div>
          <div className="max-h-[264px] divide-y divide-hairline overflow-y-auto border-t border-hairline">
            {a.failures.map((f) => (
              <div key={`${f.server}/${f.tool}/${f.rejected ? 1 : 0}/${f.error}`} className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-x-3 px-3.5 py-2">
                <div className="min-w-0">
                  {/* the server's name gives way before the tool's and the kind */}
                  <div className="flex min-w-0 items-baseline gap-1.5 text-sm">
                    <span className="max-w-full shrink-0 truncate font-mono">{f.tool}</span>
                    <span className="min-w-0 truncate text-2xs text-text-faint">{f.server}</span>
                    <span className={cn("shrink-0 text-2xs", f.rejected ? "text-warning" : "text-destructive")}>{f.rejected ? "输入被拒" : "失败"}</span>
                  </div>
                  <div className="mt-0.5 line-clamp-2 text-sub break-words text-muted-foreground" title={f.error}>{f.error}</div>
                </div>
                {/* a narrow card keeps when, the agent giving way */}
                <div className="text-right text-xs tabular-nums">
                  <div>{formatInt(f.count)} 次</div>
                  <div className="text-sub whitespace-nowrap text-text-faint">
                    {formatAgo(f.t)}
                    {f.calls[0]?.agent && <span className="@max-md:hidden"> · {f.calls[0].agent}</span>}
                  </div>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </section>
  );
}
