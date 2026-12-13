import { useState } from "react";
import { ChevronDown, ChevronLeft, ChevronRight } from "lucide-react";
import { MonthGrid } from "@/components/month-grid";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "cn";
import { dayOf } from "@/utils/links";

const day = 86_400_000;

// a day's last second, local: a key ending on a day works through it
function endOfDay(d: Date): string {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate(), 23, 59, 59).toISOString();
}

function dayName(iso: string): string {
  const d = new Date(iso);
  const year = d.getFullYear() === new Date().getFullYear() ? undefined : "numeric";
  return new Intl.DateTimeFormat("zh-CN", { year, month: "long", day: "numeric" }).format(d);
}

// the end's words on its trigger, and whether it has passed
export function endText(end: string): { text: string; past?: boolean } {
  if (!end) return { text: "不过期" };
  const left = new Date(end).getTime() - Date.now();
  if (left <= 0) return { text: `已于 ${dayName(end)}过期`, past: true };
  const days = Math.floor(left / day);
  return { text: `${dayName(end)}到期 · ${days ? `还有 ${days} 天` : "今天"}` };
}

const presets: { label: string; days: number }[] = [
  { label: "7 天", days: 7 },
  { label: "30 天", days: 30 },
  { label: "90 天", days: 90 },
  { label: "半年", days: 182 },
  { label: "一年", days: 365 },
];

// EndPicker is when a key stops working: never, a common length from
// today, or a day picked in a calendar, through which it works. It opens
// from a select's trigger, as anything that picks one value does.
export function EndPicker({ value, onChange, id }: { value: string; onChange: (end: string) => void; id?: string }) {
  const [open, setOpen] = useState(false);
  const [shown, setShown] = useState(() => new Date());
  const now = new Date();
  const today = dayOf(now.toISOString());
  const picked = value ? dayOf(value) : null;
  const thisMonth = shown.getFullYear() === now.getFullYear() && shown.getMonth() === now.getMonth();
  const { text, past } = endText(value);
  const pick = (end: string) => {
    onChange(end);
    setOpen(false);
  };
  const openWith = (o: boolean) => {
    if (o) {
      const at = value && !past ? new Date(value) : now;
      setShown(new Date(at.getFullYear(), at.getMonth(), 1));
    }
    setOpen(o);
  };
  const item = "h-7 cursor-pointer rounded-sm px-2 text-left text-xs outline-none hover:bg-foreground/[.06] focus-visible:bg-foreground/[.06]";
  return (
    <Popover open={open} onOpenChange={openWith}>
      <PopoverTrigger asChild>
        <button
          id={id}
          type="button"
          className="flex h-[27px] w-fit max-w-full cursor-pointer items-center gap-1 rounded-md bg-pill pr-1.5 pl-[9px] text-xs whitespace-nowrap text-text-secondary transition-colors outline-none hover:bg-pill-hover hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11"
        >
          <span className={cn("truncate tabular-nums", past && "text-warning")}>{text}</span>
          <ChevronDown className="size-3 shrink-0 opacity-70" />
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="flex w-auto gap-0 p-0 max-sm:flex-col">
        <div className="flex flex-col gap-0.5 border-hairline p-2 sm:w-24 sm:border-r max-sm:flex-row max-sm:flex-wrap max-sm:border-b">
          <button type="button" className={cn(item, !value && "text-primary")} onClick={() => pick("")}>不过期</button>
          {presets.map((p) => (
            <button key={p.label} type="button" className={item} onClick={() => pick(endOfDay(new Date(now.getFullYear(), now.getMonth(), now.getDate() + p.days)))}>
              {p.label}
            </button>
          ))}
        </div>
        <div className="flex w-64 flex-col gap-2 p-3">
          <div className="flex items-center justify-between">
            <Button variant="ghost" size="icon-sm" aria-label="上个月" className={cn(thisMonth && "invisible")} onClick={() => !thisMonth && setShown(new Date(shown.getFullYear(), shown.getMonth() - 1, 1))}><ChevronLeft /></Button>
            <span className="text-xs font-medium">{new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long" }).format(shown)}</span>
            <Button variant="ghost" size="icon-sm" aria-label="下个月" onClick={() => setShown(new Date(shown.getFullYear(), shown.getMonth() + 1, 1))}><ChevronRight /></Button>
          </div>
          <MonthGrid shown={shown} from={picked} to={picked} onPick={(d) => pick(endOfDay(new Date(`${d}T00:00:00`)))} allow={(d) => d >= today} />
        </div>
      </PopoverContent>
    </Popover>
  );
}
