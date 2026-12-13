import type { ReactNode } from "react";
import { cn } from "cn";

// Readout is one figure of a summary strip: the figure, its name in small
// capitals, and a line of what it is made of. meter draws a share (0 to
// 1) as a thin bar under the figure; a used share (used) turns to the
// warning colour from 70% and the danger colour from 90%, as the value.
// A value not known (null) reads as a faint word in its place, empty or
// 暂无, at the readout's height, so the strip keeps its line; its meter
// keeps its room but draws nothing, as an empty bar would read as 0%.
// hint says what the figure counts, on its name's hover, where a page
// beside it counts something like it otherwise.
// On a strip narrower than a phone's width the figure and its name are
// all it keeps: the line under them and the meter give way first, so the
// strip takes less than half the first screen.
export function Readout({ value, empty, label, hint, sub, meter, used, tone, className }: { value: ReactNode | null; empty?: string; label: string; hint?: string; sub?: ReactNode; meter?: number | null; used?: boolean; tone?: "ok" | "warn" | "bad"; className?: string }) {
  const full = used && meter ? (meter >= 0.9 ? "bad" : meter >= 0.7 ? "warn" : undefined) : undefined;
  tone ??= full;
  return (
    <div className={cn("flex min-w-0 flex-col gap-0.5 px-4 py-3.5 @max-md:px-3 @max-md:py-2.5", className)}>
      {value === null ? (
        <span className="truncate text-lg leading-[26px] text-text-faint @max-md:text-base @max-md:leading-6">{empty ?? "暂无"}</span>
      ) : (
        <span className={cn("truncate text-xl font-semibold tabular-nums @max-md:text-lg @max-md:leading-6", tone === "bad" && "text-destructive", tone === "warn" && "text-warning")}>{value}</span>
      )}
      <span className="truncate text-2xs font-semibold tracking-[.05em] text-muted-foreground" title={hint}>{label}</span>
      {meter !== undefined && (
        <span className={cn("my-1 h-1 overflow-hidden rounded-full bg-foreground/[.07] @max-md:hidden", (meter === null || value === null) && "invisible")} aria-hidden>
          {meter !== null && <i className={cn("block h-full rounded-full", full === "bad" ? "bg-destructive" : full === "warn" ? "bg-warning" : used ? "bg-chart-1" : "bg-chart-3")} style={{ width: `${Math.max(0, Math.min(1, meter)) * 100}%` }} />}
        </span>
      )}
      {/* at the cell's foot, so a row's lines under the figures line up
          whether a cell beside it has a meter or not */}
      <span className="mt-auto min-w-0 truncate text-sub text-text-faint @max-md:hidden">{sub || " "}</span>
    </div>
  );
}
