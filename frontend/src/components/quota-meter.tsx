import { cn } from "cn";
import { formatPct } from "@/utils/format";

// the colours of a share used, against the cap where one is set: the data
// scale's first colour, then warning from 70% of it, danger from 90%
const fillOf = (s: number, danger?: boolean) => (danger || s >= 0.9 ? "bg-destructive" : s >= 0.7 ? "bg-warning" : "bg-chart-1");
const saidOf = (s: number, danger?: boolean) => (danger || s >= 0.9 ? "text-destructive" : s >= 0.7 ? "text-warning" : "text-muted-foreground");

type Props = {
  name: string;
  // the share used, 0 to 1; null while what it holds is unknown
  share: number | null;
  // how far through its time the window is, 0 to 1, where known
  elapsed?: number | null;
  // the share the user capped it at, 0 to 1, where set
  cap?: number | null;
  // its hover: when it starts over, how old the reading is…
  title?: string;
  danger?: boolean;
  className?: string;
};

// QuotaMeter is an allowance window, or a budget, as a meter: its name and
// share over a thin bar, a tick where its time has got to, and the part
// past a cap the user set shaded, the cap beside the share; "—" and an
// empty bar while what it holds is unknown. It takes its container's
// width.
export function QuotaMeter({ name, share, elapsed, cap, title, danger, className }: Props) {
  const s = share === null ? 0 : Math.max(0, Math.min(1, share));
  const capped = cap != null && cap > 0 && cap < 1 ? cap : null;
  const toward = capped ? Math.min(1, s / capped) : s;
  return (
    <span className={cn("grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-1.5 gap-y-0.5", className)} title={title}>
      <span className="truncate text-2xs text-muted-foreground">{name}</span>
      <span className={cn("text-2xs tabular-nums whitespace-nowrap", share === null ? "text-text-faint" : saidOf(toward, danger))}>
        {share === null ? "—" : formatPct(s)}
        {capped !== null && <span className="text-text-faint"> / {formatPct(capped)}</span>}
      </span>
      <span className="relative col-span-2 h-1 rounded-full bg-foreground/[.07]">
        {capped !== null && <span aria-hidden className="absolute inset-y-0 right-0 rounded-r-full bg-foreground/[.12]" style={{ left: `${capped * 100}%` }} />}
        {share !== null && <i className={cn("absolute inset-y-0 left-0 rounded-full", fillOf(toward, danger))} style={{ width: `${s * 100}%` }} />}
        {elapsed != null && <span aria-hidden className="absolute -top-0.5 h-2 w-px -translate-x-1/2 bg-muted-foreground" style={{ left: `${elapsed * 100}%` }} />}
      </span>
    </span>
  );
}
