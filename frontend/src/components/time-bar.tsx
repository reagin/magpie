import { cn } from "cn";
import { formatMs } from "@/utils/format";

// TimePart is a stretch of a request's time and who spent it: magpie
// (masking, queuing, its own work), the network, or the vendor.
export type TimePart = { who: "magpie" | "net" | "vendor"; label: string; ms: number };

export const whoWords: Record<TimePart["who"], string> = { magpie: "magpie", net: "网络", vendor: "供应商" };
const whoTone: Record<TimePart["who"], string> = { magpie: "bg-chart-1", net: "bg-chart-2", vendor: "bg-chart-7" };

// a duration under ten ms keeps a tenth
export const ms1 = (n: number) => (n < 10 ? `${Math.round(n * 10) / 10} ms` : formatMs(n));

// TimeBar is where a request's time went: its total under a label (耗时
// unless told), the parts as one bar in order, each side in its colour,
// and each part named under it.
export function TimeBar({ parts, label = "耗时", className }: { parts: TimePart[]; label?: string; className?: string }) {
  const total = parts.reduce((a, p) => a + p.ms, 0) || 1;
  return (
    <div className={cn("grid max-w-[560px] gap-[5px]", className)}>
      <div className="flex items-baseline gap-2 text-text-secondary">
        <span>{label}</span>
        <span className="tabular-nums">{ms1(total)}</span>
        <span className="flex-1" />
        {(["magpie", "net", "vendor"] as const).filter((w) => parts.some((p) => p.who === w)).map((w) => (
          <span key={w} className="inline-flex items-center gap-[5px] text-sub text-muted-foreground">
            <i className={cn("size-[7px] rounded-[2px]", whoTone[w])} aria-hidden />
            {whoWords[w]}
          </span>
        ))}
      </div>
      <div className="flex h-1.5 gap-px overflow-hidden rounded-[3px] bg-border" aria-hidden>
        {parts.map((p, i) => (
          <span key={i} className={cn("min-w-0.5", whoTone[p.who])} style={{ flexGrow: p.ms / total }} />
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
