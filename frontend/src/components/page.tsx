import type { ComponentProps } from "react";
import { cn } from "cn";

// Page is a working page's body under the top bar: its blocks 12px
// apart, scrolling as one. Each block keeps the height it has with data,
// none stretched to fill the view: a list grows with its rows, and a
// page without data keeps the blocks it has with data, each showing its
// own empty state, so the page's frame stays put as data comes and goes.
export function Page({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overscroll-contain px-4 pt-1 pb-4 *:shrink-0", className)} {...props} />;
}

// PageBar is the row of tools at a page's top, 28px under the page's
// 4px, so a page's first card and its bar's controls start level
export function PageBar({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("flex min-h-7 items-center gap-1", className)} {...props} />;
}
