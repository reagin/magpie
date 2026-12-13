import { useState } from "react";
import { CalendarRange, ChevronLeft, ChevronRight } from "lucide-react";
import type { Period } from "@/api/usage.api";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { periodItems, rangeOf } from "@/hooks/use-period";
import { cn } from "cn";
import { dayOf } from "@/utils/links";

const parse = (s: string) => {
  const [y, m, d] = s.split("-").map(Number);
  return new Date(y, m - 1, d);
};
const shift = (d: Date, days: number) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + days);
const monday = (d: Date) => shift(d, -((d.getDay() + 6) % 7));
const short = (s: string) => `${Number(s.slice(5, 7))}/${Number(s.slice(8))}`;

// the label of a picked range: its days, the year too when not this one
export function rangeLabel(p: string): string {
  const r = rangeOf(p);
  if (!r) return "";
  const year = String(new Date().getFullYear());
  const name = (s: string) => (s.startsWith(year) ? short(s) : `${s.slice(0, 4)}/${short(s)}`);
  return r[0] === r[1] ? name(r[0]) : `${name(r[0])} – ${name(r[1])}`;
}

// the common ranges, ahead of the calendar
function presets(): { label: string; from: string; to: string }[] {
  const today = new Date();
  const t = new Date(today.getFullYear(), today.getMonth(), today.getDate());
  const week = monday(t);
  const month = new Date(t.getFullYear(), t.getMonth(), 1);
  return [
    { label: "昨天", from: dayOf(shift(t, -1).toISOString()), to: dayOf(shift(t, -1).toISOString()) },
    { label: "本周", from: dayOf(week.toISOString()), to: dayOf(t.toISOString()) },
    { label: "上周", from: dayOf(shift(week, -7).toISOString()), to: dayOf(shift(week, -1).toISOString()) },
    { label: "本月", from: dayOf(month.toISOString()), to: dayOf(t.toISOString()) },
    { label: "上月", from: dayOf(new Date(t.getFullYear(), t.getMonth() - 1, 1).toISOString()), to: dayOf(shift(month, -1).toISOString()) },
  ];
}

const weekdays = ["一", "二", "三", "四", "五", "六", "日"];

// a month's days from its Monday, a week to a row; the first click picks
// where the range begins, the second where it ends
function Month({ shown, from, to, hover, onHover, onPick }: { shown: Date; from: string | null; to: string | null; hover: string | null; onHover: (d: string | null) => void; onPick: (d: string) => void }) {
  const first = monday(shown);
  const today = dayOf(new Date().toISOString());
  const end = to ?? (from && hover && hover > from ? hover : from);
  const cells = Array.from({ length: 42 }, (_, i) => shift(first, i));
  return (
    <div className="grid grid-cols-7 gap-y-0.5" onMouseLeave={() => onHover(null)}>
      {weekdays.map((w) => <span key={w} className="flex h-7 items-center justify-center text-2xs text-text-faint">{w}</span>)}
      {cells.map((c) => {
        const d = dayOf(c.toISOString());
        const out = c.getMonth() !== shown.getMonth();
        const future = d > today;
        const inRange = !!from && !!end && d >= from && d <= end;
        const edge = d === from || d === end;
        return (
          <button
            key={d}
            type="button"
            disabled={future}
            onMouseEnter={() => onHover(d)}
            onClick={() => onPick(d)}
            className={cn(
              "h-8 cursor-pointer text-xs tabular-nums outline-none focus-visible:ring-1 focus-visible:ring-primary focus-visible:ring-inset disabled:cursor-default disabled:text-text-faint/50",
              out && "text-text-faint",
              inRange && "bg-primary-soft",
              edge ? "rounded-sm font-semibold text-primary ring-1 ring-primary/60 ring-inset" : !inRange && !future && "rounded-sm hover:bg-foreground/[.06]",
              d === today && !edge && "font-semibold text-primary",
            )}
          >
            {c.getDate()}
          </button>
        );
      })}
    </div>
  );
}

// PeriodPicker is the usage pages' period: the presets as segments, then
// days picked in a calendar, with the common ranges ahead of it; a picked
// range shows on its trigger in place of a segment.
export function PeriodPicker({ value, onChange }: { value: Period; onChange: (p: Period) => void }) {
  const picked = rangeOf(value);
  const [open, setOpen] = useState(false);
  const [from, setFrom] = useState<string | null>(null);
  const [to, setTo] = useState<string | null>(null);
  const [hover, setHover] = useState<string | null>(null);
  const [shown, setShown] = useState(() => new Date());
  const openWith = (o: boolean) => {
    if (o) {
      setFrom(picked?.[0] ?? null);
      setTo(picked?.[1] ?? null);
      const at = picked ? parse(picked[1]) : new Date();
      setShown(new Date(at.getFullYear(), at.getMonth(), 1));
    }
    setOpen(o);
  };
  const pick = (d: string) => {
    if (!from || to) {
      setFrom(d);
      setTo(null);
    } else if (d < from) {
      setFrom(d);
    } else setTo(d);
  };
  const apply = (a: string, b: string) => {
    onChange(`${a}..${b}`);
    setOpen(false);
  };
  const month = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long" }).format(shown);
  const thisMonth = shown.getFullYear() === new Date().getFullYear() && shown.getMonth() === new Date().getMonth();
  return (
    <div className="flex min-w-0 items-center gap-1">
      <Segmented label="时间范围" value={value} onChange={onChange} items={periodItems} />
      <Popover open={open} onOpenChange={openWith}>
        <PopoverTrigger asChild>
          <Button variant="ghost" size="sm" aria-label="选择日期范围" className={cn("h-[26px] gap-1 px-2 text-xs", picked && "bg-primary-soft text-primary hover:bg-primary-soft")}>
            <CalendarRange className="size-3.5" />
            {picked ? rangeLabel(value) : <span className="max-sm:hidden">自定义</span>}
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" className="flex w-auto gap-0 p-0 max-sm:flex-col">
          <div className="flex flex-col gap-0.5 border-hairline p-2 sm:w-24 sm:border-r max-sm:flex-row max-sm:flex-wrap max-sm:border-b">
            {presets().map((p) => (
              <button key={p.label} type="button" onClick={() => apply(p.from, p.to)} className="h-7 cursor-pointer rounded-sm px-2 text-left text-xs outline-none hover:bg-foreground/[.06] focus-visible:bg-foreground/[.06]">
                {p.label}
              </button>
            ))}
          </div>
          <div className="flex w-64 flex-col gap-2 p-3">
            <div className="flex items-center justify-between">
              <Button variant="ghost" size="icon-sm" aria-label="上个月" onClick={() => setShown(new Date(shown.getFullYear(), shown.getMonth() - 1, 1))}><ChevronLeft /></Button>
              <span className="text-xs font-medium">{month}</span>
              <Button variant="ghost" size="icon-sm" aria-label="下个月" onClick={() => !thisMonth && setShown(new Date(shown.getFullYear(), shown.getMonth() + 1, 1))} className={cn(thisMonth && "invisible")}><ChevronRight /></Button>
            </div>
            <Month shown={shown} from={from} to={to} hover={hover} onHover={setHover} onPick={pick} />
            <div className="flex items-center gap-2 border-t border-hairline pt-2">
              <span className="flex-1 truncate text-xs text-muted-foreground tabular-nums">{from ? rangeLabel(`${from}..${to ?? from}`) : "点选起止日期"}</span>
              <Button variant="ghost" size="sm" onClick={() => setOpen(false)}>取消</Button>
              <Button size="sm" onClick={() => from && apply(from, to ?? from)}>应用</Button>
            </div>
          </div>
        </PopoverContent>
      </Popover>
    </div>
  );
}
