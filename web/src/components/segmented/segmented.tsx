import type { ReactNode } from "react";
import { NavLink } from "react-router";
import { cn } from "cn";
import { useThumb } from "./use-thumb";

const well = "relative inline-flex h-8 pointer-coarse:h-12 shrink-0 items-center rounded-md bg-well p-0.5";
const item =
  "relative z-10 inline-flex h-7 pointer-coarse:h-11 pointer-coarse:min-w-11 justify-center cursor-pointer items-center gap-1.5 rounded-sm border border-transparent px-2 text-sm sm:px-3 whitespace-nowrap text-muted-foreground transition-colors duration-150 outline-none hover:text-text-secondary focus-visible:border-primary data-[current=true]:text-foreground";

function ThumbBox({ current, label, className, children }: { current?: string; label: string; className?: string; children: ReactNode }) {
  const { ref, thumb, animate } = useThumb(current);
  return (
    <div ref={ref} role="tablist" aria-label={label} className={cn(well, className)}>
      <span
        aria-hidden
        className={cn("absolute top-0.5 bottom-0.5 rounded-sm bg-thumb shadow-thumb", animate && "transition-[left,width] duration-200 ease-out", !thumb.shown && "opacity-0")}
        style={{ left: thumb.left, width: thumb.width }}
      />
      {children}
    </div>
  );
}

export type SegmentItem<T extends string> = { value: T; label: string; icon?: ReactNode };

// Segmented picks one of a few values: an inset well whose raised thumb
// slides to the current one (DESIGN.md).
export function Segmented<T extends string>({ items, value, onChange, label, className }: { items: SegmentItem<T>[]; value: T; onChange: (v: T) => void; label: string; className?: string }) {
  return (
    <ThumbBox current={value} label={label} className={className}>
      {items.map((it) => (
        <button key={it.value} type="button" role="tab" aria-selected={it.value === value} data-segment data-current={it.value === value} className={item} onClick={() => onChange(it.value)}>
          {it.icon}
          {it.label}
        </button>
      ))}
    </ThumbBox>
  );
}

export type NavItem = { to: string; label: string; icon?: ReactNode };

// SegmentedNav is the same control over the page's sections, each a link.
export function SegmentedNav({ items, current, label, className }: { items: NavItem[]; current?: string; label: string; className?: string }) {
  return (
    <ThumbBox current={current} label={label} className={className}>
      {items.map((it) => (
        <NavLink key={it.to} to={it.to} role="tab" aria-selected={it.to === current} data-segment data-current={it.to === current} className={item}>
          {it.icon}
          <span className="max-sm:sr-only">{it.label}</span>
        </NavLink>
      ))}
    </ThumbBox>
  );
}
