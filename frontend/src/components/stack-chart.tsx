import { useState, type ReactNode } from "react";
import { cn } from "cn";

// the chart colours in order, each written out whole so the styles are
// generated; the last is for what the others leave, "其他"
export const chartTones = [
  { fill: "bg-chart-1", stroke: "stroke-chart-1" },
  { fill: "bg-chart-2", stroke: "stroke-chart-2" },
  { fill: "bg-chart-3", stroke: "stroke-chart-3" },
  { fill: "bg-chart-4", stroke: "stroke-chart-4" },
  { fill: "bg-chart-5", stroke: "stroke-chart-5" },
  { fill: "bg-chart-6", stroke: "stroke-chart-6" },
];
export const otherTone = { fill: "bg-chart-7", stroke: "stroke-chart-7" };

export type ChartSeries = { name: string; fill: string; stroke: string };
// one bucket of time: its tick under the bars, its name over its
// readout, each series' value (null where it says nothing), a line
// under the readout, and what a click on it does
export type ChartBucket = { key: string; tick: string; title: string; vals: (number | null)[]; foot?: string; onPick?: () => void };

// a round top for the scale, so its lines fall on readable figures
function niceMax(v: number): number {
  if (v <= 0) return 1;
  const e = 10 ** Math.floor(Math.log10(v));
  const f = v / e;
  return (f <= 1 ? 1 : f <= 2 ? 2 : f <= 2.5 ? 2.5 : f <= 5 ? 5 : 10) * e;
}
// every nth tick, so they never crowd
const every = (n: number) => (n <= 8 ? 1 : n <= 24 ? 3 : Math.ceil(n / 8));

// StackChart draws series over buckets of time: stacked bars where they
// add up, or a line each where they do not (a speed, a wait). Hovering a
// bucket shows its figures beside it; a bucket with onPick opens on a
// click. With nothing to draw, empty takes the plot's place at its
// height, the time still ticked under it.
export function StackChart({ buckets, series, lines, fmt, axis = fmt, label, empty, className }: { buckets: ChartBucket[]; series: ChartSeries[]; lines?: boolean; fmt: (v: number | null) => string; axis?: (v: number) => string; label: string; empty?: ReactNode; className?: string }) {
  const [at, setAt] = useState<number | null>(null);
  const sum = (b: ChartBucket) => b.vals.reduce<number>((a, v) => a + (v ?? 0), 0);
  const peak = Math.max(0, ...buckets.map((b) => (lines ? Math.max(0, ...b.vals.map((v) => v ?? 0)) : sum(b))));
  const top = niceMax(peak);
  const y = (v: number) => (v / top) * 100;
  const step = every(buckets.length);
  const hovered = at !== null ? buckets[at] : null;
  const n = buckets.length;
  return (
    <div className={cn("flex flex-col gap-1.5", className)}>
      {empty && peak === 0 ? (
        <div className="flex h-48">{empty}</div>
      ) : (
        <div className="relative grid h-48 grid-cols-[52px_minmax(0,1fr)]">
          <div className="relative text-right text-2xs text-text-faint tabular-nums" aria-hidden>
            {[1, 0.5, 0].map((f) => (
              <span key={f} className="absolute right-2 -translate-y-1/2 whitespace-nowrap" style={{ top: `${(1 - f) * 100}%` }}>{f ? axis(top * f) : "0"}</span>
            ))}
          </div>
          <div className="relative" onMouseLeave={() => setAt(null)} role="img" aria-label={label}>
            {[1, 0.5, 0].map((f) => (
              <i key={f} className={cn("pointer-events-none absolute inset-x-0 h-px", f ? "bg-hairline" : "bg-border")} style={{ top: `${(1 - f) * 100}%` }} aria-hidden />
            ))}
            <div className="absolute inset-0 flex items-end gap-[3px]">
              {buckets.map((b, i) => (
                <button
                  key={b.key}
                  type="button"
                  tabIndex={-1}
                  aria-hidden
                  onMouseEnter={() => setAt(i)}
                  onClick={b.onPick}
                  className={cn("relative flex h-full min-w-0 flex-1 justify-center", b.onPick ? "cursor-pointer" : "cursor-default", at === i && "bg-foreground/[.04]")}
                >
                  {!lines && (
                    <span className="flex h-full w-full max-w-12 flex-col-reverse">
                      {b.vals.map((v, k) => (v ? <span key={k} className={cn("w-full shrink-0", series[k].fill)} style={{ height: `${y(v)}%` }} /> : null))}
                    </span>
                  )}
                </button>
              ))}
            </div>
            {lines && (
              <>
                <svg className="pointer-events-none absolute inset-0 size-full overflow-visible" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden>
                  {series.map((s, k) => {
                    const pts = buckets.flatMap((b, i) => (b.vals[k] === null ? [] : [`${((i + 0.5) / n) * 100},${100 - y(b.vals[k]!)}`]));
                    return pts.length > 1 ? <polyline key={k} points={pts.join(" ")} fill="none" className={s.stroke} strokeWidth={1.5} vectorEffect="non-scaling-stroke" strokeLinejoin="round" /> : null;
                  })}
                </svg>
                {buckets.flatMap((b, i) =>
                  b.vals.map((v, k) => (v === null ? null : <i key={`${i}-${k}`} className={cn("pointer-events-none absolute size-[5px] -translate-1/2 rounded-full", series[k].fill)} style={{ left: `${((i + 0.5) / n) * 100}%`, top: `${100 - y(v)}%` }} aria-hidden />)),
                )}
              </>
            )}
            {hovered && at !== null && (
              <div className="pointer-events-none absolute top-0 z-10 w-52 rounded-lg border bg-popover p-2.5 text-xs shadow-popover" style={at < n / 2 ? { left: `calc(${((at + 1) / n) * 100}% + 6px)` } : { right: `calc(${(1 - at / n) * 100}% + 6px)` }}>
                <div className="mb-1.5 flex items-baseline justify-between gap-2">
                  <span className="font-medium">{hovered.title}</span>
                  {!lines && series.length > 1 && <span className="font-semibold tabular-nums">{fmt(sum(hovered))}</span>}
                </div>
                <div className="grid gap-1">
                  {series.map((s, k) =>
                    hovered.vals[k] ? (
                      <div key={s.name} className="grid grid-cols-[8px_minmax(0,1fr)_auto] items-center gap-1.5">
                        <i className={cn("size-2 rounded-[2px]", s.fill)} />
                        <span className="truncate text-text-secondary">{s.name}</span>
                        <span className="tabular-nums">{fmt(hovered.vals[k])}</span>
                      </div>
                    ) : null,
                  )}
                  {!hovered.vals.some(Boolean) && <span className="text-muted-foreground">没有数据</span>}
                </div>
                {hovered.foot && <div className="mt-1.5 text-2xs text-text-faint tabular-nums">{hovered.foot}</div>}
              </div>
            )}
          </div>
        </div>
      )}
      <div className="grid grid-cols-[52px_minmax(0,1fr)]">
        <span />
        <div className="flex gap-[3px] text-2xs text-text-faint tabular-nums" aria-hidden>
          {buckets.map((b, i) => (
            <span key={b.key} className="min-w-0 flex-1 overflow-visible text-center whitespace-nowrap">{i % step === 0 ? b.tick : ""}</span>
          ))}
        </div>
      </div>
    </div>
  );
}
