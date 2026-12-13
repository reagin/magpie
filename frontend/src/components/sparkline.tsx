import { cn } from "cn";

// Sparkline is a short series as a line, its last point a dot: a row's
// trend at a glance, its readout in title (the tooltip) and label
export function Sparkline({ values, title, label, className }: { values: number[]; title: string; label: string; className?: string }) {
  const max = Math.max(1, ...values);
  const w = 72;
  const h = 20;
  const x = (i: number) => (i / Math.max(1, values.length - 1)) * w;
  const y = (v: number) => h - 2 - (v / max) * (h - 4);
  return (
    <span title={title} className={cn("inline-flex shrink-0", className)}>
      <svg width={w} height={h} viewBox={`0 0 ${w} ${h}`} className="overflow-visible" role="img" aria-label={label}>
        <polyline points={values.map((v, i) => `${x(i)},${y(v)}`).join(" ")} fill="none" className="stroke-chart-1" strokeWidth={1.5} strokeLinejoin="round" />
        <circle cx={x(values.length - 1)} cy={y(values.at(-1) ?? 0)} r={2} className="fill-chart-1" />
      </svg>
    </span>
  );
}
