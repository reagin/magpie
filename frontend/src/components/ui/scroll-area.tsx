import type { ComponentProps, Ref } from "react";
import { ScrollArea as ScrollAreaPrimitive } from "radix-ui";
import { cn } from "cn";

// ScrollArea is a region that scrolls inside: its scrollbar floats over
// the content, takes no width and shows only while the region scrolls.
// The viewport fills the region unless told otherwise.
function ScrollArea({ className, viewportClassName, viewportRef, children, ...props }: ComponentProps<typeof ScrollAreaPrimitive.Root> & { viewportClassName?: string; viewportRef?: Ref<HTMLDivElement> }) {
  return (
    <ScrollAreaPrimitive.Root type="scroll" scrollHideDelay={700} data-slot="scroll-area" className={cn("relative overflow-hidden", className)} {...props}>
      <ScrollAreaPrimitive.Viewport ref={viewportRef} data-slot="scroll-area-viewport" className={cn("h-full w-full rounded-[inherit] outline-none [&>div]:!block", viewportClassName)}>
        {children}
      </ScrollAreaPrimitive.Viewport>
      <ScrollBar />
      <ScrollAreaPrimitive.Corner />
    </ScrollAreaPrimitive.Root>
  );
}

// ScrollBar fades in while the region scrolls and out after it stops
function ScrollBar({ className, orientation = "vertical", ...props }: ComponentProps<typeof ScrollAreaPrimitive.ScrollAreaScrollbar>) {
  return (
    <ScrollAreaPrimitive.ScrollAreaScrollbar
      forceMount
      data-slot="scroll-area-scrollbar"
      orientation={orientation}
      className={cn(
        "flex touch-none p-px transition-opacity duration-200 ease-out select-none data-[state=hidden]:pointer-events-none data-[state=hidden]:opacity-0",
        orientation === "vertical" ? "h-full w-2" : "h-2 flex-col",
        className,
      )}
      {...props}
    >
      <ScrollAreaPrimitive.ScrollAreaThumb className="relative flex-1 rounded-full bg-foreground/25 hover:bg-foreground/40" />
    </ScrollAreaPrimitive.ScrollAreaScrollbar>
  );
}

export { ScrollArea, ScrollBar };
