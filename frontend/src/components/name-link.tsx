import type { ReactNode } from "react";
import { cn } from "cn";

// Opener gives what opens the thing an id names, or none where there is
// nothing to open: an id the page does not know, so a name never leads
// nowhere.
export type Opener = (id?: string) => (() => void) | undefined;

// NameLink is a name that opens what it names, as a quiet link: the
// text's own colour over a dashed underline, solid under the pointer or
// the keyboard's focus. Its click goes no further, so a row it sits in
// does not open as well. Without onOpen it is the name alone.
export function NameLink({ onOpen, className, children }: { onOpen?: () => void; className?: string; children: ReactNode }) {
  if (!onOpen) return <>{children}</>;
  return (
    <button
      type="button"
      aria-haspopup="dialog"
      onClick={(e) => {
        e.stopPropagation();
        onOpen();
      }}
      className={cn(
        "inline cursor-pointer text-left underline decoration-muted-foreground/60 decoration-dashed decoration-1 underline-offset-2 outline-none hover:decoration-current hover:decoration-solid focus-visible:decoration-primary focus-visible:decoration-solid",
        className,
      )}
    >
      {children}
    </button>
  );
}
