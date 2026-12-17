import type { ComponentProps } from "react";
import { cn } from "cn";

// Page is a working page's body under the top bar: its blocks 12px
// apart, scrolling as one. Each block keeps the height it has with data,
// none stretched to fill the view: a list grows with its rows, and a
// page without data keeps the blocks it has with data, each showing its
// own empty state, so the page's frame stays put as data comes and goes.
// A page that is one table under its bar gives the table the rest of the
// view instead (flex-1 and a least height), its rows scrolling inside.
export function Page({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overscroll-contain px-4 pt-1 pb-4 *:shrink-0", className)} {...props} />;
}

// PageBar is the row of tools at a page's top, 28px under the page's
// 4px, so a page's first card and its bar's controls start level
export function PageBar({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("flex min-h-7 items-center gap-1", className)} {...props} />;
}

// StickyBar holds a page's bar in its Page: in its place under the blocks
// above it, then, once they scroll away, at the very top of the Page. Its
// ground covers the Page's 4px above the bar and the 12px gap under it, so
// nothing scrolling under it shows through.
export function StickyBar({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("sticky -top-1 z-10 -mt-1 -mb-3 bg-background pt-1 pb-3", className)} {...props} />;
}
