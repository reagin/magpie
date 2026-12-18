import type { ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { AlertCircle, Loader2 } from "lucide-react";
import { cn } from "cn";

type Props = { className?: string };

// The loading, empty and failed states of a data region, centred in it.
// The region decides the height; these keep one padding as the least
// they need, which is a list's whole height while it has no rows.
export function RegionLoading({ className }: Props) {
  return (
    <div className={cn("flex flex-1 items-center justify-center py-10 text-muted-foreground", className)} role="status">
      <Loader2 className="size-5 animate-spin" aria-hidden />
      <span className="sr-only">正在加载</span>
    </div>
  );
}

// children is a way on from the empty region, such as a link to where
// its data is
export function RegionEmpty({ icon: Icon, title, className, children }: Props & { icon: LucideIcon; title: string; children?: ReactNode }) {
  return (
    <div className={cn("flex flex-1 flex-col items-center justify-center gap-2 py-10 text-muted-foreground", className)}>
      <Icon className="size-6 text-text-faint" strokeWidth={1.6} aria-hidden />
      <p className="text-sm">{title}</p>
      {children}
    </div>
  );
}

export function RegionError({ title, error, className }: Props & { title: string; error: unknown }) {
  return (
    <div className={cn("flex flex-1 flex-col items-center justify-center gap-1 py-10 text-center", className)} role="alert">
      <AlertCircle className="mb-1 size-6 text-destructive" strokeWidth={1.6} aria-hidden />
      <p className="text-sm font-medium">{title}</p>
      <p className="max-w-md text-xs text-muted-foreground select-text">{error instanceof Error ? error.message : String(error)}</p>
    </div>
  );
}
