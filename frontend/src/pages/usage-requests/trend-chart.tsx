import { useState } from "react";
import { ArrowLeftRight } from "lucide-react";
import { speedOf, ttftOf, type Bucket, type Ledger, type Part, type Share } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { chartTones, otherTone, StackChart, type ChartBucket } from "@/components/stack-chart";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatAxis, formatBytes, formatInt, formatMs, formatPct, formatTokens } from "@/utils/format";
import { bucketTick, bucketTitle } from "@/utils/buckets";
import { dayOf } from "@/utils/links";

export type Metric = "tokens" | "cost" | "calls" | "speed" | "ttft" | "traffic";
const metrics: { value: Metric; label: string }[] = [
  { value: "tokens", label: "Token" },
  { value: "cost", label: "费用" },
  { value: "calls", label: "请求" },
  { value: "speed", label: "速度 tok/s" },
  { value: "ttft", label: "首字" },
  { value: "traffic", label: "流量" },
];
// a sum over time stacks; a speed or a wait is drawn as a line per series
const stacks = (m: Metric) => m !== "speed" && m !== "ttft";

export type Dim = "model" | "modelAt" | "provider" | "agent" | "callerKey";
const dimNames: Record<Dim, string> = { model: "模型", modelAt: "模型 · 供应商", provider: "供应商", agent: "Agent", callerKey: "网关密钥" };

const shown = 6;

type Sums = { calls: number; cost: number; tokens: number; timed?: number; ttft_ms?: number; decode_ms?: number; decode_out?: number; tps?: number; up_bytes?: number; down_bytes?: number };

// a metric of a part, a point or a whole period's share; null where it
// says nothing (a speed of no timed answer)
function valueOf(s: Sums, m: Metric): number | null {
  switch (m) {
    case "tokens":
      return s.tokens;
    case "cost":
      return s.cost;
    case "calls":
      return s.calls;
    case "traffic":
      return (s.up_bytes ?? 0) + (s.down_bytes ?? 0);
    case "speed":
      return s.tps || speedOf(s);
    case "ttft":
      return ttftOf(s);
  }
}
const sumsOf = (t: Share | Bucket): Sums => ({ ...t, tokens: t.input + t.output + t.cache_read + t.cache_write });

// the name a series is shown by; calls with no gateway key are said so
const nameOf = (s: Share) => (s.id === "none" && s.name === "No gateway key" ? "无网关密钥" : s.name || s.id);

// TrendChart is the period's calls over time by one metric, told apart by
// a dimension: the six largest series and the rest, stacked where the
// metric adds up and as lines where it does not. A bucket shows its
// figures on hover, and a day's opens it; the rail beside ranks the
// series over the period, and a row keeps that series' requests.
export function TrendChart({ l, onPick, onDay }: { l: Ledger; onPick: (dim: Dim, s: Share) => void; onDay: (day: string) => void }) {
  const money = useMoney();
  const [metric, setMetric] = useState<Metric>("tokens");
  const dims = (Object.keys(dimNames) as Dim[]).filter((d) => (l.by[d]?.length ?? 0) > 0);
  const [dimPicked, setDim] = useState<Dim>("model");
  const dim = dims.includes(dimPicked) ? dimPicked : dims[0];

  const fmt = (v: number | null) => (v === null ? "—" : metric === "tokens" ? formatTokens(v) : metric === "cost" ? money(v, l.provider) : metric === "calls" ? formatInt(v) : metric === "traffic" ? formatBytes(v) : metric === "speed" ? `${Math.round(v)} tok/s` : formatMs(v));
  // the scale's figures, short: a speed without its unit, which the tab names
  const axis = (v: number) => (metric === "tokens" || metric === "calls" || metric === "speed" ? formatAxis(v) : metric === "traffic" ? formatAxis(v, "bytes") : fmt(v));

  const shares = dim ? l.by[dim] ?? [] : [];
  const ranked = [...shares].sort((a, b) => (stacks(metric) ? (valueOf(sumsOf(b), metric) ?? 0) - (valueOf(sumsOf(a), metric) ?? 0) : b.calls - a.calls));
  const top = ranked.filter((s) => !stacks(metric) || (valueOf(sumsOf(s), metric) ?? 0) > 0).slice(0, shown);
  const rest = ranked.filter((s) => !top.includes(s));
  const part = (b: Bucket, id: string): Part | undefined => (dim ? b.by?.[dim]?.[id] : undefined);
  const canDay = l.bucket === "day";
  const periodTotal = valueOf(sumsOf(l as unknown as Share), metric);

  // each bucket's figures: the top series', then what the rest add up to
  const buckets: ChartBucket[] = l.series.map((b) => {
    const vals = top.map((s) => {
      const p = part(b, s.id);
      return p ? valueOf(p, metric) : null;
    });
    const total = valueOf(sumsOf(b), metric);
    if (stacks(metric)) vals.push(total !== null ? Math.max(0, total - vals.reduce<number>((a, v) => a + (v ?? 0), 0)) : null);
    return {
      key: b.time,
      tick: bucketTick(b.time, l.bucket),
      title: bucketTitle(b.time, l.bucket),
      vals,
      foot: `${formatInt(b.calls)} 个请求${b.errors ? ` · ${formatInt(b.errors)} 次失败` : ""}${canDay && b.calls ? " · 点击查看这一天" : ""}`,
      onPick: canDay && b.calls ? () => onDay(dayOf(b.time)) : undefined,
    };
  });
  const series = [...top.map((s, k) => ({ name: nameOf(s), ...chartTones[k] })), ...(stacks(metric) ? [{ name: "其他", ...otherTone }] : [])];

  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 flex-wrap items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="mr-1 text-sm font-semibold">趋势</span>
        <Segmented label="指标" size="sm" value={metric} onChange={setMetric} items={metrics} />
        <span className="flex-1" />
        {dims.length > 0 && dim && (
          <Select value={dim} onValueChange={(v) => setDim(v as Dim)}>
            <SelectTrigger size="sm" aria-label="拆分维度"><span className="text-muted-foreground">按</span><SelectValue /></SelectTrigger>
            <SelectContent align="end">
              {dims.map((d) => <SelectItem key={d} value={d}>{dimNames[d]}</SelectItem>)}
            </SelectContent>
          </Select>
        )}
      </div>
      <div className="grid grid-cols-1 @3xl:grid-cols-[minmax(0,1fr)_248px]">
        <StackChart buckets={buckets} series={series} lines={!stacks(metric)} fmt={fmt} axis={axis} label={`${metrics.find((m) => m.value === metric)?.label}趋势`} empty={l.total ? undefined : <RegionEmpty icon={ArrowLeftRight} title="没有请求" />} className="px-3.5 pt-4 pb-3" />
        <div className="flex min-w-0 flex-col border-hairline @max-3xl:border-t @3xl:border-l">
          <div className="flex h-9 items-center justify-between px-3.5 text-2xs font-semibold tracking-[.05em] text-muted-foreground">
            <span>{dim ? dimNames[dim] : ""}排名</span>
            {stacks(metric) && <span className="tabular-nums">{fmt(periodTotal)}</span>}
          </div>
          <div className="max-h-[204px] overflow-y-auto pb-1.5">
            {top.map((s, k) => {
              const v = valueOf(sumsOf(s), metric);
              const share = stacks(metric) && periodTotal ? (v ?? 0) / periodTotal : null;
              return (
                <button key={s.id} type="button" onClick={() => dim && onPick(dim, s)} title={`只看 ${nameOf(s)} 的请求`} className="grid w-full cursor-pointer grid-cols-[8px_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 px-3.5 py-1.5 text-left outline-none hover:bg-foreground/[.035] focus-visible:bg-foreground/[.05]">
                  <i className={cn("size-2 rounded-[2px]", chartTones[k].fill)} aria-hidden />
                  <span className="flex min-w-0 items-center gap-1.5 text-xs">
                    {s.icon && s.icon !== "generic" && <ProviderIcon name={s.icon} className="size-3.5 shrink-0" />}
                    <span className="truncate">{nameOf(s)}</span>
                  </span>
                  <span className="text-xs font-medium tabular-nums">{fmt(v)}</span>
                  {share !== null && (
                    <>
                      <span />
                      <span className="h-1 overflow-hidden rounded-full bg-foreground/[.06]"><i className={cn("block h-full rounded-full", chartTones[k].fill)} style={{ width: `${share * 100}%` }} /></span>
                      <span className="text-2xs text-text-faint tabular-nums">{formatPct(share)}</span>
                    </>
                  )}
                </button>
              );
            })}
            {rest.length > 0 && (
              <div className="grid grid-cols-[8px_minmax(0,1fr)_auto] items-center gap-x-2 px-3.5 py-1.5 text-xs text-muted-foreground">
                <i className={cn("size-2 rounded-[2px]", otherTone.fill)} aria-hidden />
                <span>其他 {rest.length} 项</span>
                <span className="tabular-nums">{stacks(metric) ? fmt(rest.reduce((a, s) => a + (valueOf(sumsOf(s), metric) ?? 0), 0)) : ""}</span>
              </div>
            )}
            {!top.length && <p className="px-3.5 py-2 text-xs text-muted-foreground">这段时间没有可比的数据</p>}
          </div>
        </div>
      </div>
    </section>
  );
}
