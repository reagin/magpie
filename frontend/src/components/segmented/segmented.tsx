import type { ReactNode } from "react";
import { cn } from "cn";
import { edgeMask, useThumb } from "./use-thumb";

// note: a faint count after the label, as a day's requests (data-note, for
// a narrow place to leave out)
export type SegmentItem<T extends string> = { value: T; label: string; icon?: ReactNode; title?: string; note?: string };

// Segmented picks one of a few values: magpie's grey segments, the
// current one a white thumb that slides to it (DESIGN.md). small is the
// sort switch's size.
export function Segmented<T extends string>({ items, value, onChange, label, size = "default", className }: { items: SegmentItem<T>[]; value: T; onChange: (v: T) => void; label: string; size?: "default" | "sm"; className?: string }) {
  const { ref, thumb, animate, clip } = useThumb(value);
  return (
    <div ref={ref} role="radiogroup" aria-label={label} style={edgeMask(clip)} className={cn("relative inline-flex max-w-full shrink-0 items-center overflow-x-auto rounded-md bg-pill p-0.5 [scrollbar-width:none]", className)}>
      <span
        aria-hidden
        className={cn("absolute top-0.5 bottom-0.5 rounded-xs bg-mark-fill shadow-thumb", animate && "transition-[left,width] duration-200 ease-in-out", !thumb.shown && "opacity-0")}
        style={{ left: thumb.left, width: thumb.width }}
      />
      {items.map((it) => (
        <button
          key={it.value}
          type="button"
          role="radio"
          aria-checked={it.value === value}
          title={it.title}
          data-segment
          data-current={it.value === value}
          onClick={() => onChange(it.value)}
          className={cn(
            "relative z-10 inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-xs whitespace-nowrap text-muted-foreground transition-colors duration-150 outline-none hover:text-text-secondary focus-visible:ring-1 focus-visible:ring-primary data-[current=true]:text-mark pointer-coarse:h-10",
            size === "sm" ? "h-5 px-2 text-2xs" : "h-[22px] px-2.5 text-xs",
          )}
        >
          {it.icon}
          {it.label}
          {it.note && <span data-note className="text-text-faint tabular-nums">{it.note}</span>}
        </button>
      ))}
    </div>
  );
}
