"use client"

import * as React from "react"
import { cn } from "cn"
import { Switch as SwitchPrimitive } from "radix-ui"

// Switch is magpie's ink switch. Keyboard focus is drawn inside it, as a
// ring in the accent on its thumb, so it shows on either state's track.
function Switch({
  className,
  size = "default",
  ...props
}: React.ComponentProps<typeof SwitchPrimitive.Root> & {
  size?: "sm" | "default"
}) {
  return (
    <SwitchPrimitive.Root
      data-slot="switch"
      data-size={size}
      className={cn(
        "peer group/switch inline-flex shrink-0 cursor-pointer items-center rounded-[10px] p-0.5 transition-colors outline-none disabled:cursor-default disabled:opacity-50 data-[size=default]:h-[19px] data-[size=default]:w-8 data-[size=sm]:h-4 data-[size=sm]:w-7 data-[state=checked]:bg-mark data-[state=unchecked]:bg-border",
        className
      )}
      {...props}
    >
      <SwitchPrimitive.Thumb
        data-slot="switch-thumb"
        className={cn(
          "pointer-events-none block rounded-full bg-white shadow-[0_1px_2px_rgba(0,0,0,.25)] group-focus-visible/switch:ring-2 group-focus-visible/switch:ring-primary group-focus-visible/switch:ring-inset data-[state=checked]:bg-card dark:data-[state=checked]:bg-background transition-transform duration-200 ease-out group-data-[size=default]/switch:size-[15px] group-data-[size=sm]/switch:size-3 group-data-[size=default]/switch:data-[state=checked]:translate-x-[13px] group-data-[size=sm]/switch:data-[state=checked]:translate-x-3 data-[state=unchecked]:translate-x-0"
        )}
      />
    </SwitchPrimitive.Root>
  )
}

export { Switch }
