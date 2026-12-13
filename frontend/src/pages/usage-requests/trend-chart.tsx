import { useState } from "react";
import { speedOf, ttftOf, type Bucket, type Ledger, type Part, type Share } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { Segmented } from "@/components/segmented";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatBytes, formatInt, formatMs, formatPct, formatTokens } from "@/utils/format";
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
// each series' colour, written out whole so the styles are generated
const fills = ["bg-chart-1", "bg-chart-2", "bg-chart-3", "bg-chart-4", "bg-chart-5", "bg-chart-6"];
const strokes = ["stroke-chart-1", "stroke-chart-2", "stroke-chart-3", "stroke-chart-4", "stroke-chart-5", "stroke-chart-6"];
const otherFill = "bg-chart-7";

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

// a round top for the scale, so its lines fall on readable figures
function niceMax(v: number): number {
  if (v <= 0) return 1;
  const e = 10 ** Math.floor(Math.log10(v));
  const f = v / e;
  return (f <= 1 ? 1 : f <= 2 ? 2 : f <= 2.5 ? 2.5 : f <= 5 ? 5 : 10) * e;
}

const hour = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
const date = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" });
// a bucket's name under the bars, and in full over its readout
const tick = (b: Bucket, bucket: string) => (bucket === "hour" ? String(new Date(b.time).getHours()).padStart(2, "0") : date.format(new Date(b.time)));
const span = (b: Bucket, bucket: string) => (bucket === "hour" ? `${date.format(new Date(b.time))} ${hour.format(new Date(b.time))} 起一小时` : bucket === "week" ? `${date.format(new Date(b.time))} 起一周` : date.format(new Date(b.time)));
const every = (n: number) => (n <= 8 ? 1 : n <= 24 ? 3 : Math.ceil(n / 8));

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
  const [at, setAt] = useState<number | null>(null);

  const fmt = (v: number | null) => (v === null ? "—" : metric === "tokens" ? formatTokens(v) : metric === "cost" ? money(v, l.provider) : metric === "calls" ? formatInt(v) : metric === "traffic" ? formatBytes(v) : metric === "speed" ? `${Math.round(v)} tok/s` : formatMs(v));

  // the scale's figures, short: a speed without its unit, which the tab names
  const axis = (v: number) => (metric === "speed" ? String(Math.round(v)) : fmt(v));

  const shares = dim ? l.by[dim] ?? [] : [];
  const ranked = [...shares].sort((a, b) => (stacks(metric) ? (valueOf(sumsOf(b), metric) ?? 0) - (valueOf(sumsOf(a), metric) ?? 0) : b.calls - a.calls));
  const top = ranked.filter((s) => !stacks(metric) || (valueOf(sumsOf(s), metric) ?? 0) > 0).slice(0, shown);
  const rest = ranked.filter((s) => !top.includes(s));
  const series = l.series;
  const part = (b: Bucket, id: string): Part | undefined => (dim ? b.by?.[dim]?.[id] : undefined);

  // each bucket's figures: the top series', then the rest of its total
  const rows = series.map((b) => {
    const vals = top.map((s) => {
      const p = part(b, s.id);
      return p ? valueOf(p, metric) : null;
    });
    const total = valueOf(sumsOf(b), metric);
    const restV = stacks(metric) && total !== null ? Math.max(0, total - vals.reduce<number>((a, v) => a + (v ?? 0), 0)) : null;
    return { b, vals, restV, total };
  });
  const peak = Math.max(0, ...rows.map((r) => (stacks(metric) ? r.total ?? 0 : Math.max(0, ...r.vals.map((v) => v ?? 0)))));
  const top1 = niceMax(peak);
  const step = every(series.length);
  const y = (v: number) => (v / top1) * 100;
  const hovered = at !== null ? rows[at] : null;
  const canDay = l.bucket === "day";
  const periodTotal = valueOf(sumsOf(l as unknown as Share), metric);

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
        <div className="relative flex flex-col gap-1.5 px-3.5 pt-4 pb-3">
          <div className="relative grid h-48 grid-cols-[52px_minmax(0,1fr)]">
            <div className="relative text-right text-2xs text-text-faint tabular-nums" aria-hidden>
              {[1, 0.5, 0].map((f) => (
                <span key={f} className="absolute right-2 -translate-y-1/2 whitespace-nowrap" style={{ top: `${(1 - f) * 100}%` }}>{f ? axis(top1 * f) : "0"}</span>
              ))}
            </div>
            <div className="relative" onMouseLeave={() => setAt(null)} role="img" aria-label={`${metrics.find((m) => m.value === metric)?.label}趋势`}>
              {[1, 0.5, 0].map((f) => (
                <i key={f} className={cn("pointer-events-none absolute inset-x-0 h-px", f ? "bg-hairline" : "bg-border")} style={{ top: `${(1 - f) * 100}%` }} aria-hidden />
              ))}
              <div className="absolute inset-0 flex items-end gap-[3px]">
                {rows.map((r, i) => (
                  <button
                    key={r.b.time}
                    type="button"
                    tabIndex={-1}
                    aria-hidden
                    onMouseEnter={() => setAt(i)}
                    onClick={canDay && (r.total ?? 0) > 0 ? () => onDay(dayOf(r.b.time)) : undefined}
                    className={cn("relative flex h-full min-w-0 flex-1 flex-col-reverse", canDay && (r.total ?? 0) > 0 && "cursor-pointer", at === i && "bg-foreground/[.04]")}
                  >
                    {stacks(metric) && (
                      <>
                        {r.vals.map((v, k) => (v ? <span key={k} className={cn("w-full shrink-0", fills[k])} style={{ height: `${y(v)}%` }} /> : null))}
                        {r.restV ? <span className={cn("w-full shrink-0", otherFill)} style={{ height: `${y(r.restV)}%` }} /> : null}
                      </>
                    )}
                  </button>
                ))}
              </div>
              {!stacks(metric) && (
                <>
                  <svg className="pointer-events-none absolute inset-0 size-full overflow-visible" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden>
                    {top.map((_, k) => {
                      const pts = rows.flatMap((r, i) => (r.vals[k] === null ? [] : [`${((i + 0.5) / rows.length) * 100},${100 - y(r.vals[k]!)}`]));
                      return pts.length > 1 ? <polyline key={k} points={pts.join(" ")} fill="none" className={strokes[k]} strokeWidth={1.5} vectorEffect="non-scaling-stroke" strokeLinejoin="round" /> : null;
                    })}
                  </svg>
                  {rows.flatMap((r, i) =>
                    r.vals.map((v, k) => (v === null ? null : <i key={`${i}-${k}`} className={cn("pointer-events-none absolute size-[5px] -translate-1/2 rounded-full", fills[k])} style={{ left: `${((i + 0.5) / rows.length) * 100}%`, top: `${100 - y(v)}%` }} aria-hidden />)),
                  )}
                </>
              )}
              {hovered && at !== null && (
                <div
                  className="pointer-events-none absolute top-0 z-10 w-52 rounded-lg border bg-popover p-2.5 text-xs shadow-popover"
                  style={at < rows.length / 2 ? { left: `calc(${((at + 1) / rows.length) * 100}% + 6px)` } : { right: `calc(${(1 - at / rows.length) * 100}% + 6px)` }}
                >
                  <div className="mb-1.5 flex items-baseline justify-between gap-2">
                    <span className="font-medium">{span(hovered.b, l.bucket)}</span>
                    {stacks(metric) && <span className="font-semibold tabular-nums">{fmt(hovered.total)}</span>}
                  </div>
                  <div className="grid gap-1">
                    {top.map((s, k) =>
                      hovered.vals[k] ? (
                        <div key={s.id} className="grid grid-cols-[8px_minmax(0,1fr)_auto] items-center gap-1.5">
                          <i className={cn("size-2 rounded-[2px]", fills[k])} />
                          <span className="truncate text-text-secondary">{nameOf(s)}</span>
                          <span className="tabular-nums">{fmt(hovered.vals[k])}</span>
                        </div>
                      ) : null,
                    )}
                    {hovered.restV ? (
                      <div className="grid grid-cols-[8px_minmax(0,1fr)_auto] items-center gap-1.5">
                        <i className={cn("size-2 rounded-[2px]", otherFill)} />
                        <span className="text-text-secondary">其他</span>
                        <span className="tabular-nums">{fmt(hovered.restV)}</span>
                      </div>
                    ) : null}
                    {!hovered.total && !hovered.vals.some(Boolean) && <span className="text-muted-foreground">没有请求</span>}
                  </div>
                  <div className="mt-1.5 text-2xs text-text-faint tabular-nums">{formatInt(hovered.b.calls)} 个请求{hovered.b.errors ? ` · ${formatInt(hovered.b.errors)} 次失败` : ""}{canDay && (hovered.total ?? 0) > 0 ? " · 点击查看这一天" : ""}</div>
                </div>
              )}
            </div>
          </div>
          <div className="grid grid-cols-[52px_minmax(0,1fr)]">
            <span />
            <div className="flex gap-[3px] text-2xs text-text-faint tabular-nums" aria-hidden>
              {rows.map((r, i) => (
                <span key={r.b.time} className="min-w-0 flex-1 overflow-visible text-center whitespace-nowrap">{i % step === 0 ? tick(r.b, l.bucket) : ""}</span>
              ))}
            </div>
          </div>
        </div>
        <div className="flex min-w-0 flex-col border-hairline max-@3xl:border-t @3xl:border-l">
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
                  <i className={cn("size-2 rounded-[2px]", fills[k])} aria-hidden />
                  <span className="flex min-w-0 items-center gap-1.5 text-xs">
                    {s.icon && s.icon !== "generic" && <ProviderIcon name={s.icon} className="size-3.5 shrink-0" />}
                    <span className="truncate">{nameOf(s)}</span>
                  </span>
                  <span className="text-xs font-medium tabular-nums">{fmt(v)}</span>
                  {share !== null && (
                    <>
                      <span />
                      <span className="h-1 overflow-hidden rounded-full bg-foreground/[.06]"><i className={cn("block h-full rounded-full", fills[k])} style={{ width: `${share * 100}%` }} /></span>
                      <span className="text-2xs text-text-faint tabular-nums">{formatPct(share)}</span>
                    </>
                  )}
                </button>
              );
            })}
            {rest.length > 0 && (
              <div className="grid grid-cols-[8px_minmax(0,1fr)_auto] items-center gap-x-2 px-3.5 py-1.5 text-xs text-muted-foreground">
                <i className={cn("size-2 rounded-[2px]", otherFill)} aria-hidden />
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
