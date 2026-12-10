import { X } from "lucide-react";
import { cn } from "cn";

export type Status = "ok" | "warn" | "fail" | "off";

// StatusMark is a state's mark (DESIGN.md): a dot for ok and warn, an ×
// for a failure, so it reads without its colour too, and a ring for off.
export function StatusMark({ status, className }: { status: Status; className?: string }) {
  if (status === "fail") {
    return <X aria-hidden className={cn("size-3 shrink-0 text-destructive", className)} strokeWidth={3} />;
  }
  return (
    <span
      aria-hidden
      className={cn(
        "inline-block size-2 shrink-0 rounded-full",
        status === "ok" && "bg-success",
        status === "warn" && "bg-warning",
        status === "off" && "border border-text-faint",
        className,
      )}
    />
  );
}
