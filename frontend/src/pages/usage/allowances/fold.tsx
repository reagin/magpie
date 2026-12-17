import type { ReactNode } from "react";
import { cn } from "cn";

// Fold is what a card shows only in full: open, its height eases out from
// nothing on the movement curve while it fades in, sooner; shut, it eases
// back to nothing, kept out of the keyboard's way and screen readers'. At
// once under reduced motion (globals.css).
export function Fold({ open, children, className }: { open: boolean; children: ReactNode; className?: string }) {
  return (
    <div
      inert={!open}
      className={cn("grid transition-[grid-template-rows,opacity] duration-[260ms,160ms] ease-[cubic-bezier(.2,.8,.2,1),ease-out]", open ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0")}
    >
      <div className={cn("min-h-0 overflow-hidden", className)}>{children}</div>
    </div>
  );
}
