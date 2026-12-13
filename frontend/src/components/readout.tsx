import type { ReactNode } from "react";
import { cn } from "cn";

// Readout is one figure of a summary strip: the figure, its name in small
// capitals, and a line of what it is made of. meter draws a share (0 to
// 1) as a thin bar under the figure.
export function Readout({ value, label, sub, meter, tone, className }: { value: ReactNode; label: string; sub?: ReactNode; meter?: number | null; tone?: "ok" | "warn" | "bad"; className?: string }) {
  return (
    <div className={cn("flex min-w-0 flex-col gap-0.5 px-4 py-3.5", className)}>
      <span className={cn("truncate text-xl font-semibold tabular-nums", tone === "bad" && "text-destructive", tone === "warn" && "text-warning")}>{value}</span>
      <span className="text-2xs font-semibold tracking-[.05em] text-muted-foreground">{label}</span>
      {meter !== undefined && (
        <span className="my-1 h-1 overflow-hidden rounded-full bg-foreground/[.07]" aria-hidden>
          {meter !== null && <i className="block h-full rounded-full bg-chart-3" style={{ width: `${Math.max(0, Math.min(1, meter)) * 100}%` }} />}
        </span>
      )}
      <span className="min-w-0 truncate text-sub text-text-faint">{sub || " "}</span>
    </div>
  );
}
