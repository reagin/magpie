import type { ComponentProps, ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import { cn } from "cn";

// List is one card of rows divided by hairlines (DESIGN.md).
export function List({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("divide-y divide-hairline overflow-hidden rounded-card border bg-card", className)} {...props} />;
}

// ListRow is magpie's row: a logo, a name over a line of small text, and
// what it says at its end. A row that opens its editor shows the chevron,
// turned down while open, and takes the editor's ground while open, so
// the two read as one block.
export function ListRow({ icon, name, nameAside, sub, end, open, onOpen, className }: { icon?: ReactNode; name: ReactNode; nameAside?: ReactNode; sub?: ReactNode; end?: ReactNode; open?: boolean; onOpen?: () => void; className?: string }) {
  return (
    <div className={cn("flex min-h-12 items-center gap-3 py-[7px] pr-3 pl-3.5", onOpen && "cursor-pointer hover:bg-surface-2", onOpen && open && "bg-surface-2", className)} onClick={onOpen} data-morph-row={onOpen ? "" : undefined}>
      {icon && <span className="flex shrink-0" onClick={(e) => e.stopPropagation()}>{icon}</span>}
      <div className="min-w-0 flex-1" data-morph-who>
        <div className="flex min-w-0 items-center gap-2">
          {onOpen ? (
            <button type="button" className="min-w-0 cursor-pointer truncate text-left text-sm font-medium tracking-[-.005em] outline-none focus-visible:underline" aria-expanded={open} onClick={(e) => { e.stopPropagation(); onOpen(); }}>
              {name}
            </button>
          ) : (
            <span className="min-w-0 truncate text-sm font-medium tracking-[-.005em]">{name}</span>
          )}
          {nameAside}
        </div>
        {sub && <div className="mt-px truncate text-sub text-muted-foreground">{sub}</div>}
      </div>
      {end && <div className="flex shrink-0 items-center gap-3" onClick={(e) => e.stopPropagation()}>{end}</div>}
      {onOpen && <ChevronRight className={cn("size-[11px] shrink-0 text-text-faint transition-transform duration-200", open && "rotate-90")} strokeWidth={2.4} aria-hidden />}
    </div>
  );
}

// RowEditor is the editor a row opens in place, under it.
export function RowEditor({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn("flex flex-col gap-3 bg-surface-2 px-3.5 py-3", className)}>{children}</div>;
}

// SectionLabel names a group of cards, above them.
export function SectionLabel({ children, aside, className }: { children: ReactNode; aside?: ReactNode; className?: string }) {
  return (
    <div className={cn("flex min-h-6 items-center justify-between gap-2 px-0.5", className)}>
      <span className="shrink-0 text-2xs font-semibold tracking-[.05em] whitespace-nowrap text-muted-foreground">{children}</span>
      {aside}
    </div>
  );
}

// MaskedKey is a key as a row shows it: its mask, in the monospace face,
// after its state's dot; without it (mark false) where the row's own
// status mark says the state.
export function MaskedKey({ masked, on = true, mark = true }: { masked: string; on?: boolean; mark?: boolean }) {
  return (
    <span className="flex min-w-0 items-center gap-1.5 font-mono text-2xs text-muted-foreground" title={masked}>
      {mark && <span className={cn("size-[5px] shrink-0 rounded-full", on ? "bg-success" : "bg-text-faint")} aria-hidden />}
      <span className="min-w-0 max-w-32 truncate">{masked}</span>
    </span>
  );
}

// Tag is a small capsule: a routing's kind, a model's id.
export function Tag({ children, mono, className }: { children: ReactNode; mono?: boolean; className?: string }) {
  return mono ? (
    <span className={cn("rounded-xs bg-surface-2 px-[5px] font-mono text-2xs font-medium text-text-secondary", className)}>{children}</span>
  ) : (
    <span className={cn("inline-flex h-[18px] items-center rounded-full px-2 text-2xs text-muted-foreground ring-1 ring-border ring-inset", className)}>{children}</span>
  );
}
