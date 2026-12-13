import { useState, type ReactNode } from "react";
import { ChevronDown, Plus, X } from "lucide-react";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "cn";

// a time of day typed as 6, 6:30, 0630, 18点 or 6.30, as 06:30; null when
// it names none
export function parseClock(text: string): string | null {
  const m = /^(\d{1,2})(?:[:：.点时]?(\d{2}))?[点时]?$/.exec(text.trim());
  if (!m) return null;
  const h = Number(m[1]);
  const min = Number(m[2] ?? 0);
  return h < 24 && min < 60 ? `${String(h).padStart(2, "0")}:${String(min).padStart(2, "0")}` : null;
}

const pill = "flex h-6 w-fit cursor-pointer items-center gap-1 rounded-md bg-pill px-[9px] text-xs whitespace-nowrap text-text-secondary tabular-nums transition-colors outline-none hover:bg-pill-hover hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11";

// ClockPicker opens on its trigger: a field for any time of day, then the
// whole hours to pick from, and, with empty, a choice for none. picked
// are the times shown as picked; many keeps it open, each pick toggling.
function ClockPicker({ picked, onPick, empty, many, children }: { picked: string[]; onPick: (at: string) => void; empty?: string; many?: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [bad, setBad] = useState(false);
  const pick = (at: string) => {
    onPick(at);
    setTyped("");
    if (!many) setOpen(false);
  };
  const hour = "h-7 cursor-pointer rounded-md text-xs tabular-nums outline-none hover:bg-accent focus-visible:bg-accent";
  return (
    <Popover open={open} onOpenChange={(o) => { setOpen(o); setTyped(""); setBad(false); }}>
      <PopoverTrigger asChild>{children}</PopoverTrigger>
      <PopoverContent align="end" className="flex w-[264px] flex-col gap-2 p-2">
        <Input
          autoFocus
          inputMode="numeric"
          aria-label="时刻"
          aria-invalid={bad || undefined}
          placeholder="输入时刻，如 6:30，回车确定"
          className="tabular-nums"
          value={typed}
          onChange={(e) => { setTyped(e.target.value); setBad(false); }}
          onKeyDown={(e) => {
            if (e.key !== "Enter") return;
            e.preventDefault();
            const at = parseClock(typed);
            if (at) pick(at);
            else setBad(true);
          }}
        />
        {empty && (
          <button type="button" className={cn("h-7 cursor-pointer rounded-md px-2 text-left text-ctl outline-none hover:bg-accent focus-visible:bg-accent", !picked.length && "text-primary")} onClick={() => pick("")}>
            {empty}
          </button>
        )}
        <div className="grid grid-cols-6 gap-0.5" role="group" aria-label="整点">
          {Array.from({ length: 24 }, (_, h) => {
            const at = `${String(h).padStart(2, "0")}:00`;
            const on = picked.includes(at);
            return (
              <button key={at} type="button" aria-pressed={on} className={cn(hour, on && "bg-primary-soft text-primary hover:bg-primary-soft")} onClick={() => pick(at)}>
                {h}:00
              </button>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}

// ClocksField is a few times of day, each taken away by its ×, one added
// from the picker, at most max; they are kept earliest first.
export function ClocksField({ value, onChange, label, max = 6 }: { value: string[]; onChange: (v: string[]) => void; label: string; max?: number }) {
  const toggle = (at: string) => {
    if (!at) return;
    const next = value.includes(at) ? value.filter((t) => t !== at) : value.length < max ? [...value, at] : value;
    if (next !== value) onChange(next.toSorted());
  };
  return (
    <div className="flex flex-wrap items-center justify-end gap-1.5" role="group" aria-label={label}>
      {value.map((t) => (
        <span key={t} className="flex h-6 items-center rounded-md bg-pill pr-0.5 pl-2 text-xs text-foreground tabular-nums pointer-coarse:h-11">
          {t}
          <button type="button" aria-label={`移除 ${t}`} className="grid size-5 cursor-pointer place-items-center rounded text-text-faint pointer-coarse:size-10 outline-none hover:text-foreground focus-visible:text-foreground" onClick={() => onChange(value.filter((x) => x !== t))}>
            <X className="size-3" />
          </button>
        </span>
      ))}
      {value.length < max && (
        <ClockPicker picked={value} onPick={toggle} many>
          <button type="button" className={pill} aria-label={`添加${label}`}>
            <Plus className="size-3" />
            {value.length ? "添加" : "添加时刻"}
          </button>
        </ClockPicker>
      )}
    </div>
  );
}

// ClockField is one time of day, or none, which empty names.
export function ClockField({ id, value, onChange, label, empty }: { id?: string; value: string; onChange: (v: string) => void; label: string; empty: string }) {
  return (
    <ClockPicker picked={value ? [value] : []} onPick={(at) => at !== value && onChange(at)} empty={empty}>
      <button id={id} type="button" aria-label={label} className={cn(pill, "pr-1.5")}>
        {value || empty}
        <ChevronDown className="size-3 shrink-0 opacity-70" />
      </button>
    </ClockPicker>
  );
}
