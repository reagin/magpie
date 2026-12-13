import type { ReactNode } from "react";
import { cn } from "cn";

// Readout is one figure of a summary strip: the figure, its name in small
// capitals, and a line of what it is made of. meter draws a share (0 to
// 1) as a thin bar under the figure; a used share (used) turns to the
// warning colour from 70% and the danger colour from 90%, as the value.
// A value not known (null) reads as a faint word in its place, empty or
// 暂无, at the readout's height, so the strip keeps its line.
export function Readout({ value, empty, label, sub, meter, used, tone, className }: { value: ReactNode | null; empty?: string; label: string; sub?: ReactNode; meter?: number | null; used?: boolean; tone?: "ok" | "warn" | "bad"; className?: string }) {
  const full = used && meter ? (meter >= 0.9 ? "bad" : meter >= 0.7 ? "warn" : undefined) : undefined;
  tone ??= full;
  return (
    <div className={cn("flex min-w-0 flex-col gap-0.5 px-4 py-3.5", className)}>
      {value === null ? (
        <span className="truncate text-lg leading-[26px] text-text-faint">{empty ?? "暂无"}</span>
      ) : (
        <span className={cn("truncate text-xl font-semibold tabular-nums", tone === "bad" && "text-destructive", tone === "warn" && "text-warning")}>{value}</span>
      )}
      <span className="text-2xs font-semibold tracking-[.05em] text-muted-foreground">{label}</span>
      {meter !== undefined && (
        <span className="my-1 h-1 overflow-hidden rounded-full bg-foreground/[.07]" aria-hidden>
          {meter !== null && <i className={cn("block h-full rounded-full", full === "bad" ? "bg-destructive" : full === "warn" ? "bg-warning" : used ? "bg-chart-1" : "bg-chart-3")} style={{ width: `${Math.max(0, Math.min(1, meter)) * 100}%` }} />}
        </span>
      )}
      <span className="min-w-0 truncate text-sub text-text-faint">{sub || " "}</span>
    </div>
  );
}
