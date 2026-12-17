import type { QuotaLine, QuotaPoint } from "@/api/usage.api";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { formatPct } from "@/utils/format";
import { windowName } from "@/utils/quota";
import { curveTime, cycleBreak, cycleOf, cycleSpan, etaText, fullTime, rangeDays, type Range, type Recorded } from "./allowances.utils";

const W = 300;
const H = 52;
const at = (p: QuotaPoint) => new Date(p.at).getTime();

// pathOf is a line's points in [x0, x1] as path data on the W×H box, a new
// subpath at each cycle's start; the point before x0 goes along, so the
// line reaches the box's edge, and a lone point is a dot
function pathOf(points: QuotaPoint[], x0: number, x1: number): string {
  const X = (t: number) => ((t - x0) / (x1 - x0)) * W;
  const Y = (v: number) => H - (Math.max(0, Math.min(100, v)) / 100) * H;
  let d = "";
  let prev: QuotaPoint | null = null;
  for (let i = 0; i < points.length; i++) {
    const p = points[i];
    const next = points[i + 1];
    if (at(p) < x0 && (!next || at(next) < x0 || cycleBreak(p, next))) continue;
    if (prev && at(p) > x1 && at(prev) > x1) break;
    const brk = !prev || cycleBreak(prev, p);
    d += `${brk ? "M" : "L"}${X(at(p)).toFixed(1)} ${Y(p.left).toFixed(1)}`;
    if (brk && (!next || cycleBreak(p, next))) d += "h0.01";
    prev = p;
  }
  return d;
}

// CyclePick is the curve's picker of the cycles recorded: the one running,
// or one before it, which the card's meters show too
export type CyclePick = { cycles: Recorded[]; picked: Recorded | null; onPick: (id: string | null) => void };

// QuotaCurve is what was left of an account's windows over the range, a
// line each in the chart colours, under its meters: each with its even
// burn dashed, full at its cycle's start to empty at its reset (a window
// far shorter than the span drawn without one, and only its current
// cycle), and a dotted line at now; its head says when the pace runs it
// out, and where cycles are recorded picks one; its legend has each
// window's last reading. None with nothing read.
export function QuotaCurve({ lines, range, pick }: { lines: QuotaLine[]; range: Range; pick?: CyclePick }) {
  const now = Date.now();
  const past = pick?.picked ?? null;
  const drawn = lines
    .map((l) => (past ? { ...l, points: l.points.filter((p) => at(p) >= past.start && at(p) <= past.end) } : l))
    .filter((l) => l.points.length > 0);
  if (!drawn.length) return null;
  let x0 = Infinity;
  let x1 = now;
  if (past) [x0, x1] = [past.start, past.end];
  else if (rangeDays(range)) x0 = now - rangeDays(range) * 86_400_000;
  else
    for (const l of drawn) {
      const c = cycleOf(l.points);
      x0 = Math.min(x0, c.start);
      if (c.reset !== null) x1 = Math.max(x1, c.reset);
    }
  if (!(x1 - x0 >= 60_000)) x0 = x1 - 3_600_000;
  const X = (t: number) => ((t - x0) / (x1 - x0)) * W;
  const etas = past ? [] : drawn.map((l) => etaText(l.points, now)).filter(Boolean);
  const eta = etas.find((e) => e.includes("用完")) ?? etas[0] ?? "";
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <div className="flex min-w-0 items-baseline gap-2 text-2xs text-muted-foreground">
        <span className="shrink-0">剩余额度走势</span>
        {pick && pick.cycles.length > 0 && range === "cycle" && (
          <Select value={past?.id ?? "now"} onValueChange={(v) => pick.onPick(v === "now" ? null : v)}>
            <SelectTrigger size="sm" aria-label="看哪个周期" className="-my-1 h-5 shrink-0 bg-transparent px-1 text-2xs text-text-faint data-[size=sm]:h-5">
              {past ? "历史周期" : <SelectValue />}
            </SelectTrigger>
            <SelectContent align="start">
              <SelectItem value="now">本周期</SelectItem>
              {pick.cycles.map((c) => (
                <SelectItem key={c.id} value={c.id} className="tabular-nums">
                  {cycleSpan(c)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
        {(eta || past) && (
          <span className="ml-auto min-w-0 truncate text-text-faint" title={past ? undefined : eta}>
            {past ? `周期结束于 ${curveTime(past.end, now)}` : eta}
          </span>
        )}
      </div>
      <div title="实线：剩余额度。虚线：匀速，周期开始时满、重置时用完；实线在虚线之上能撑到重置，在其下会提前用完">
        <svg
          viewBox={`0 0 ${W} ${H}`}
          preserveAspectRatio="none"
          className="h-[52px] w-full overflow-visible"
          role="img"
          aria-label={`剩余额度走势：${drawn.map((l) => `${windowName(l.name)} ${formatPct(l.points[l.points.length - 1].left / 100)}`).join("，")}`}
        >
          {[0, 50, 100].map((v) => (
            <line key={v} x1={0} x2={W} y1={H - (v / 100) * H} y2={H - (v / 100) * H} className="stroke-border" strokeWidth={1} vectorEffect="non-scaling-stroke" />
          ))}
          {drawn.map((l, i) => {
            const color = `var(--chart-${(i % 7) + 1})`;
            const c = cycleOf(l.points);
            const short = c.reset !== null && c.reset - c.start < (x1 - x0) / 12;
            let pts = l.points;
            if (short && !rangeDays(range)) {
              const cur = pts.filter((p) => at(p) >= c.start);
              pts = cur.length ? cur : pts.slice(-1);
            }
            return (
              <g key={l.name}>
                {c.reset !== null && c.start < c.reset && !short && (
                  <line x1={X(c.start)} y1={0} x2={X(c.reset)} y2={H} stroke={color} strokeOpacity={0.45} strokeWidth={1} strokeDasharray="3 3" vectorEffect="non-scaling-stroke" />
                )}
                <path d={pathOf(pts, x0, x1)} fill="none" stroke={color} strokeWidth={1.5} strokeLinecap="round" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
              </g>
            );
          })}
          {now >= x0 && now < x1 && <line x1={X(now)} x2={X(now)} y1={0} y2={H} className="stroke-text-faint" strokeWidth={1} strokeDasharray="1 2" vectorEffect="non-scaling-stroke" />}
        </svg>
      </div>
      <div className="flex justify-between text-2xs text-text-faint tabular-nums">
        <span>{curveTime(x0, now)}</span>
        <span>{curveTime(x1, now)}</span>
      </div>
      <div className="flex min-w-0 flex-wrap gap-x-3 gap-y-0.5 text-2xs">
        {drawn.map((l, i) => {
          const last = l.points[l.points.length - 1];
          const recent = l.points.slice(-8).reverse().map((p) => `${formatPct(p.left / 100)} · ${fullTime(p.at)}`);
          return (
            <span key={l.name} className="flex min-w-0 items-center gap-1.5" title={[`${windowName(l.name)}：剩余 ${formatPct(last.left / 100)}，读取于 ${fullTime(last.at)}`, "最近的读数：", ...recent].join("\n")}>
              <i aria-hidden className="size-[7px] shrink-0 rounded-full" style={{ background: `var(--chart-${(i % 7) + 1})` }} />
              <span className="truncate text-muted-foreground">{windowName(l.name)}</span>
              <span className="font-semibold text-text-secondary tabular-nums">{formatPct(last.left / 100)}</span>
            </span>
          );
        })}
      </div>
    </div>
  );
}
