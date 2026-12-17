import type { BalanceTrend } from "@/api/usage.api";
import { curveTime, fullTime, rangeDays, untilText, type Range } from "./allowances.utils";

const W = 300;
const H = 52;

// BalanceCurve is a balance over the range, as magpie read it, with the
// line fitted through it since the last top-up dashed on to where it runs
// out when that is within what is shown; its head says when that is, or
// that it is used up, its legend the balance and what goes a day. None
// with under two readings.
export function BalanceCurve({ trend, amount, range }: { trend: BalanceTrend; amount: (v: number) => string; range: Range }) {
  const pts = trend.points.map((p) => ({ at: new Date(p.at).getTime(), v: p.amount }));
  if (pts.length < 2) return null;
  const now = Date.now();
  const last = pts[pts.length - 1];
  const out = last.v > 0 && trend.runsOut ? new Date(trend.runsOut).getTime() : null;
  let x0 = rangeDays(range) ? now - rangeDays(range) * 86_400_000 : pts[0].at;
  if (now - x0 < 60_000) x0 = now - 3_600_000;
  let x1 = now;
  if (out && out > now && out - now <= now - x0) x1 = out;
  const top = Math.max(...pts.filter((p) => p.at >= x0).map((p) => p.v), last.v, trend.fitStart ?? 0) * 1.08 || 1;
  const X = (t: number) => ((t - x0) / (x1 - x0)) * W;
  const Y = (v: number) => H - (Math.max(0, Math.min(top, v)) / top) * H;
  let d = "";
  for (let i = 0; i < pts.length; i++) {
    const p = pts[i];
    const next = pts[i + 1];
    if (p.at < x0 && next && next.at < x0) continue;
    d += `${d ? "L" : "M"}${X(p.at).toFixed(1)} ${Y(p.v).toFixed(1)}`;
  }
  const from = trend.fitFrom ? new Date(trend.fitFrom).getTime() : null;
  const slope = from !== null ? ((trend.fitNow ?? 0) - (trend.fitStart ?? 0)) / (now - from || 1) : 0;
  const pace = out ? `按此速度，预计 ${untilText(Math.max(out, now + 60_000), now).replace("后", "")}后用完` : last.v > 0 ? "" : "已用完";
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <div className="flex min-w-0 items-baseline justify-between gap-2 text-2xs text-muted-foreground">
        <span className="shrink-0">余额走势</span>
        {pace && <span className="min-w-0 truncate text-text-faint" title={out ? fullTime(out) : undefined}>{pace}</span>}
      </div>
      <div title="实线：magpie 读到的余额，或填写的余额减去之后的花费。虚线：自上次充值以来拟合的直线，延伸到用完">
        <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className="h-[52px] w-full overflow-visible" role="img" aria-label={`余额走势${pace ? `：${pace}` : ""}`}>
          {[0, 0.5, 1].map((f) => (
            <line key={f} x1={0} x2={W} y1={H - f * H} y2={H - f * H} className="stroke-border" strokeWidth={1} vectorEffect="non-scaling-stroke" />
          ))}
          {from !== null && (
            <line x1={X(from)} y1={Y(trend.fitStart ?? 0)} x2={X(x1)} y2={Y((trend.fitStart ?? 0) + slope * (x1 - from))} stroke="var(--chart-1)" strokeOpacity={0.45} strokeWidth={1} strokeDasharray="3 3" vectorEffect="non-scaling-stroke" />
          )}
          {d && <path d={d} fill="none" stroke="var(--chart-1)" strokeWidth={1.5} strokeLinecap="round" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />}
          {x1 > now && <line x1={X(now)} x2={X(now)} y1={0} y2={H} className="stroke-text-faint" strokeWidth={1} strokeDasharray="1 2" vectorEffect="non-scaling-stroke" />}
        </svg>
      </div>
      <div className="flex justify-between text-2xs text-text-faint tabular-nums">
        <span>{curveTime(x0, now)}</span>
        <span>{curveTime(x1, now)}</span>
      </div>
      <div className="flex min-w-0 flex-wrap gap-x-3 gap-y-0.5 text-2xs">
        <span className="flex min-w-0 items-center gap-1.5" title={["最近的读数：", ...pts.slice(-8).reverse().map((p) => `${amount(p.v)} · ${fullTime(p.at)}`)].join("\n")}>
          <i aria-hidden className="size-[7px] shrink-0 rounded-full bg-chart-1" />
          <span className="text-muted-foreground">余额</span>
          <span className="font-semibold text-text-secondary tabular-nums">{amount(last.v)}</span>
        </span>
        {trend.perDay && trend.perDay > 0 ? <span className="text-muted-foreground">约每天 {amount(trend.perDay)}</span> : null}
      </div>
    </div>
  );
}
