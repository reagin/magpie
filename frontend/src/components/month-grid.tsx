import { cn } from "cn";
import { dayOf } from "@/utils/links";

export const shift = (d: Date, days: number) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + days);
export const monday = (d: Date) => shift(d, -((d.getDay() + 6) % 7));

const weekdays = ["一", "二", "三", "四", "五", "六", "日"];

// MonthGrid is a month's days from its Monday, a week to a row, as
// YYYY-MM-DD: the days from from to to (or to the one hovered while only
// from is picked) washed in the accent, their ends ringed, and only the
// days allow lets picked.
export function MonthGrid({ shown, from, to, hover, onHover, onPick, allow }: { shown: Date; from: string | null; to: string | null; hover?: string | null; onHover?: (d: string | null) => void; onPick: (d: string) => void; allow: (d: string) => boolean }) {
  const first = monday(shown);
  const today = dayOf(new Date().toISOString());
  const end = to ?? (from && hover && hover > from ? hover : from);
  const cells = Array.from({ length: 42 }, (_, i) => shift(first, i));
  return (
    <div className="grid grid-cols-7 gap-y-0.5" onMouseLeave={() => onHover?.(null)}>
      {weekdays.map((w) => <span key={w} className="flex h-7 items-center justify-center text-2xs text-text-faint">{w}</span>)}
      {cells.map((c) => {
        const d = dayOf(c.toISOString());
        const out = c.getMonth() !== shown.getMonth();
        const off = !allow(d);
        const inRange = !!from && !!end && d >= from && d <= end;
        const edge = d === from || d === end;
        return (
          <button
            key={d}
            type="button"
            disabled={off}
            onMouseEnter={() => onHover?.(d)}
            onClick={() => onPick(d)}
            className={cn(
              "h-8 cursor-pointer text-xs tabular-nums outline-none focus-visible:ring-1 focus-visible:ring-primary focus-visible:ring-inset disabled:cursor-default disabled:text-text-faint/50",
              out && "text-text-faint",
              inRange && "bg-primary-soft",
              edge ? "rounded-sm font-semibold text-primary ring-1 ring-primary/60 ring-inset" : !inRange && !off && "rounded-sm hover:bg-foreground/[.06]",
              d === today && !edge && "font-semibold text-primary",
            )}
          >
            {c.getDate()}
          </button>
        );
      })}
    </div>
  );
}
