import { cn } from "cn";

// UserAvatar is the signed-in user's picture, or their first letter in a
// ring when they have none. className sizes it.
export function UserAvatar({ name, src, className }: { name: string; src?: string; className?: string }) {
  const base = "shrink-0 rounded-full";
  return src ? (
    <img src={src} alt="" draggable={false} className={cn(base, "object-cover select-none", className)} />
  ) : (
    <span aria-hidden className={cn(base, "grid place-items-center border border-border bg-card font-semibold text-text-secondary uppercase", className)}>
      {name.slice(0, 1) || "?"}
    </span>
  );
}
