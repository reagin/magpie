import { cn } from "cn";
import { List } from "./list";

// how long each row's name and line are drawn, so the rows read as rows
// of different things rather than one stamped five times
const names = ["w-28", "w-[92px]", "w-[78px]", "w-24", "w-16"];
const subs = ["w-[min(260px,64%)]", "w-[min(200px,52%)]", "w-[min(232px,58%)]", "w-[min(180px,48%)]", "w-[min(220px,56%)]"];

// ListSkeleton is a list's card while it is first read: rows in the shape
// of the rows to come (a logo, a name over its line, a key at the end),
// so the card has its size before they arrive.
export function ListSkeleton({ rows = 5, className }: { rows?: number; className?: string }) {
  return (
    <List role="status" aria-busy="true" aria-label="正在加载" className={className}>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} aria-hidden className="flex min-h-12 items-center gap-3 py-[7px] pr-3 pl-3.5">
          <span className="skeleton size-[22px] shrink-0 rounded-md" />
          <div className="flex min-w-0 flex-1 flex-col gap-1.5">
            <span className={cn("skeleton h-[11px]", names[i % names.length])} />
            <span className={cn("skeleton h-2", subs[i % subs.length])} />
          </div>
          <span className="skeleton h-[18px] w-16 shrink-0 rounded-full" />
        </div>
      ))}
    </List>
  );
}
