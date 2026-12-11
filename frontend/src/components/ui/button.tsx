import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"
import { cn } from "cn"
import { Slot } from "radix-ui"

// magpie's buttons (DESIGN.md): the text button (ghost), the tinted
// primary (default), the framed action (outline), and their sizes
const buttonVariants = cva(
  "inline-flex shrink-0 cursor-pointer items-center justify-center gap-1 rounded-sm border border-transparent text-xs whitespace-nowrap transition-colors outline-none focus-visible:border-primary disabled:pointer-events-none disabled:opacity-50 aria-invalid:border-destructive pointer-coarse:min-h-11 pointer-coarse:min-w-11 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-3.5",
  {
    variants: {
      variant: {
        default: "border-primary-line bg-primary-soft font-medium text-primary hover:border-primary/70",
        destructive: "text-ctl hover:bg-destructive-soft hover:text-destructive",
        outline: "border-border bg-card text-text-secondary shadow-[0_1px_1px_rgba(0,0,0,.04)] hover:border-muted-foreground hover:bg-surface-2 hover:text-foreground",
        secondary: "bg-pill text-text-secondary hover:bg-pill-hover hover:text-foreground",
        ghost: "text-ctl hover:bg-pill hover:text-foreground",
        link: "text-primary underline-offset-4 hover:underline",
      },
      size: {
        default: "h-[23px] px-[7px]",
        xs: "h-5 px-1.5 text-2xs",
        sm: "h-[22px] px-1.5",
        action: "h-[27px] px-2.5",
        lg: "h-9 rounded-md px-4 text-sm",
        icon: "size-7 rounded-md [&_svg:not([class*='size-'])]:size-4",
        "icon-xs": "size-5 [&_svg:not([class*='size-'])]:size-3",
        "icon-sm": "size-6",
        "icon-lg": "size-9",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  }
)

function Button({
  className,
  variant = "default",
  size = "default",
  asChild = false,
  ...props
}: React.ComponentProps<"button"> &
  VariantProps<typeof buttonVariants> & {
    asChild?: boolean
  }) {
  const Comp = asChild ? Slot.Root : "button"

  return (
    <Comp
      data-slot="button"
      data-variant={variant}
      data-size={size}
      className={cn(buttonVariants({ variant, size, className }))}
      {...props}
    />
  )
}

export { Button, buttonVariants }
