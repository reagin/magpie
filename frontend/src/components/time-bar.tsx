import { cn } from "cn";
import { formatMs } from "@/utils/format";

// TimePart is a stretch of a request's time and who spent it: magpie
// (masking, queuing, its own work), the network, or the vendor.
export type TimePart = { who: "magpie" | "net" | "vendor"; label: string; ms: number };

export const whoWords: Record<TimePart["who"], string> = { magpie: "magpie", net: "网络", vendor: "供应商" };
const whoTone: Record<TimePart["who"], string> = { magpie: "bg-chart-1", net: "bg-chart-2", vendor: "bg-chart-7" };

// a duration under ten ms keeps a tenth
export const ms1 = (n: number) => (n < 10 ? `${Math.round(n * 10) / 10} ms` : formatMs(n));

// TimeBar is where a request's time went: each side's sum, the parts as
// one bar in order, and each part named under it.
export function TimeBar({ parts, className }: { parts: TimePart[]; className?: string }) {
  const total = parts.reduce((a, p) => a + p.ms, 0) || 1;
  const sums = new Map<TimePart["who"], number>();
  for (const p of parts) sums.set(p.who, (sums.get(p.who) ?? 0) + p.ms);
  return (
    <div className={cn("grid max-w-[560px] gap-[5px]", className)}>
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-text-secondary">
        <span>时间花在哪里</span>
        {[...sums].map(([w, ms]) => (
          <span key={w} className="inline-flex items-center gap-[5px] tabular-nums">
            <i className={cn("size-[7px] rounded-[2px]", whoTone[w])} aria-hidden />
            {whoWords[w]} {ms1(ms)}
          </span>
        ))}
      </div>
      <div className="flex h-1.5 gap-px overflow-hidden rounded-[3px] bg-border" aria-hidden>
        {parts.map((p, i) => (
          <span key={i} className={cn("min-w-0.5", whoTone[p.who])} style={{ flexGrow: p.ms / total }} title={`${p.label} ${ms1(p.ms)}`} />
        ))}
      </div>
      <ul className="flex flex-wrap gap-x-3.5 gap-y-0.5">
        {parts.map((p, i) => (
          <li key={i} className="inline-flex items-center gap-[5px] text-sub">
            <i className={cn("size-[7px] rounded-[2px]", whoTone[p.who])} aria-hidden />
            <span>{p.label}</span>
            <span className="text-text-secondary tabular-nums">{ms1(p.ms)}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
