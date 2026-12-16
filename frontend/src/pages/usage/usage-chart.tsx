import { useState } from "react";
import { BarChart3 } from "lucide-react";
import { speedOf, ttftOf, type Bucket, type UsageState } from "@/api/usage.api";
import { RegionEmpty } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { chartTones, StackChart, type ChartBucket } from "@/components/stack-chart";
import { useMoney } from "@/hooks/use-money";
import { formatAxis, formatBytes, formatInt, formatMs, formatTokens } from "@/utils/format";
import { bucketTick, bucketTitle } from "@/utils/buckets";

type Metric = "tokens" | "cost" | "calls" | "traffic" | "speed" | "ttft";
const metrics: { value: Metric; label: string }[] = [
  { value: "tokens", label: "Token" },
  { value: "cost", label: "费用" },
  { value: "calls", label: "请求" },
  { value: "traffic", label: "流量" },
  { value: "speed", label: "速度 tok/s" },
  { value: "ttft", label: "首字" },
];

// what each metric is made of, a series a part: the tokens by kind, the
// calls by how they went, the bytes by way; a speed and a wait are one
// line
const parts: Record<Metric, { name: string; of: (b: Bucket) => number | null }[]> = {
  tokens: [
    { name: "输入", of: (b) => b.input },
    { name: "输出", of: (b) => b.output },
    { name: "缓存读取", of: (b) => b.cache_read },
    { name: "缓存写入", of: (b) => b.cache_write },
  ],
  cost: [{ name: "费用", of: (b) => b.cost }],
  calls: [
    { name: "成功", of: (b) => b.calls - b.errors },
    { name: "失败", of: (b) => b.errors },
  ],
  traffic: [
    { name: "上行", of: (b) => b.up_bytes ?? 0 },
    { name: "下行", of: (b) => b.down_bytes ?? 0 },
  ],
  speed: [{ name: "输出速度", of: (b) => speedOf(b) }],
  ttft: [{ name: "首字耗时", of: (b) => ttftOf(b) }],
};
// failures take the fourth colour, so they stand apart from the first
const tones: Record<Metric, number[]> = { tokens: [0, 1, 2, 3], cost: [0], calls: [0, 3], traffic: [0, 4], speed: [0], ttft: [0] };

// UsageChart is the period's calls hour by hour or day by day, by one
// metric split into what it is made of; a bucket's figures show on hover.
// A period without calls says so (empty) where the bars would be.
export function UsageChart({ u, empty }: { u: UsageState; empty: string }) {
  const money = useMoney();
  const [metric, setMetric] = useState<Metric>("tokens");
  const lines = metric === "speed" || metric === "ttft";
  const fmt = (v: number | null) => (v === null ? "—" : metric === "tokens" ? formatTokens(v) : metric === "cost" ? money(v) : metric === "calls" ? formatInt(v) : metric === "traffic" ? formatBytes(v) : metric === "speed" ? `${Math.round(v)} tok/s` : formatMs(v));
  const axis = (v: number) => (metric === "tokens" || metric === "calls" || metric === "speed" ? formatAxis(v) : metric === "traffic" ? formatAxis(v, "bytes") : fmt(v));
  const ps = parts[metric];
  const series = ps.map((p, k) => ({ name: p.name, ...chartTones[tones[metric][k]] }));
  const buckets: ChartBucket[] = u.series.map((b) => ({
    key: b.time,
    tick: bucketTick(b.time, u.bucket),
    title: bucketTitle(b.time, u.bucket),
    vals: ps.map((p) => p.of(b)),
    foot: `${formatInt(b.calls)} 次调用${b.errors ? ` · ${formatInt(b.errors)} 次失败` : ""}`,
  }));
  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 flex-wrap items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="mr-1 text-sm font-semibold">趋势</span>
        <Segmented label="指标" size="sm" value={metric} onChange={setMetric} items={metrics} />
        <span className="flex-1" />
        {series.length > 1 && (
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-2xs text-muted-foreground" aria-hidden>
            {/* the legend names what the bars hold: a kind with nothing in
                the period draws nothing, so it is left out */}
            {series.filter((_, k) => buckets.some((b) => (b.vals[k] ?? 0) > 0)).map((s) => (
              <span key={s.name} className="flex items-center gap-1.5"><i className={`size-2 rounded-[2px] ${s.fill}`} />{s.name}</span>
            ))}
          </span>
        )}
      </div>
      <StackChart buckets={buckets} series={series} lines={lines} fmt={fmt} axis={axis} label={`各时段${metrics.find((m) => m.value === metric)?.label}`} empty={u.calls ? undefined : <RegionEmpty icon={BarChart3} title={empty} />} className="px-3.5 pt-4 pb-3" />
    </section>
  );
}
