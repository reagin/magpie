// One look for every list that floats over the page: a select's options,
// the dropdown and right-click menus, the model picker. Its surface, an
// item 28px tall (taller only for an item with a second line), and a list
// no taller than the room there is or 18rem, scrolling inside past it.

export const menuSurface = "z-50 min-w-[8rem] overflow-x-hidden overflow-y-auto overscroll-contain rounded-md border bg-popover text-popover-foreground shadow-popover pop"

export const menuItem =
  "relative flex min-h-7 cursor-default items-center gap-2 rounded-md px-2 py-1 text-ctl outline-hidden select-none focus:bg-accent focus:text-accent-foreground data-[disabled]:pointer-events-none data-[disabled]:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4 [&_svg:not([class*='text-'])]:text-muted-foreground"

// the most each kind of list is tall, from the room Radix measures for it
export const menuMax = {
  select: "max-h-[min(var(--radix-select-content-available-height),18rem)]",
  dropdown: "max-h-[min(var(--radix-dropdown-menu-content-available-height),18rem)]",
  context: "max-h-[min(var(--radix-context-menu-content-available-height),18rem)]",
}
