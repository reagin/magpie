import * as React from "react"
import { cn } from "cn"

// it grows with what it holds up to the height its use caps, so it has no
// handle to drag
function Textarea({ className, ...props }: React.ComponentProps<"textarea">) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(
        "flex field-sizing-content min-h-16 w-full resize-none rounded-md border border-input bg-card px-[9px] py-1.5 text-xs pointer-coarse:text-[16px] transition-[color,box-shadow] outline-none placeholder:text-text-faint focus-visible:border-text-faint disabled:cursor-default disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40",
        className
      )}
      {...props}
    />
  )
}

export { Textarea }
