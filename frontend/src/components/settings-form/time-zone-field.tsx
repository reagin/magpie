import { useEffect, useMemo, useRef, useState } from "react";
import { Check, ChevronDown, Search } from "lucide-react";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "cn";

type Zone = { id: string; offset: number; name: string; words: string };

// the offset a zone is at now, in minutes east of UTC
function offsetOf(id: string, now = new Date()): number {
  const part = new Intl.DateTimeFormat("en-US", { timeZone: id, timeZoneName: "longOffset" }).formatToParts(now).find((p) => p.type === "timeZoneName")?.value ?? "";
  const m = /([+-])(\d{1,2}):?(\d{2})?/.exec(part);
  return m ? (m[1] === "-" ? -1 : 1) * (Number(m[2]) * 60 + Number(m[3] ?? 0)) : 0;
}

// UTC+8, UTC-3:30, UTC
function offsetText(min: number) {
  if (!min) return "UTC";
  const a = Math.abs(min);
  return `UTC${min < 0 ? "-" : "+"}${Math.floor(a / 60)}${a % 60 ? `:${String(a % 60).padStart(2, "0")}` : ""}`;
}

// every IANA zone the browser knows, by its offset now and then its name,
// each with its name in Chinese where there is one; worked out once
let known: Zone[] | undefined;
function zones(): Zone[] {
  if (known) return known;
  const now = new Date();
  const ids = Intl.supportedValuesOf("timeZone");
  if (!ids.includes("UTC")) ids.unshift("UTC");
  known = ids
    .map((id) => {
      const offset = offsetOf(id, now);
      const generic = new Intl.DateTimeFormat("zh-CN", { timeZone: id, timeZoneName: "longGeneric" }).formatToParts(now).find((p) => p.type === "timeZoneName")?.value ?? "";
      const name = /^(GMT|UTC)/.test(generic) ? "" : generic;
      return { id, offset, name, words: `${id} ${id.replace(/_/g, " ")} ${name} ${offsetText(offset)} gmt${offsetText(offset).slice(3)}`.toLowerCase() };
    })
    .sort((a, b) => a.offset - b.offset || a.id.localeCompare(b.id));
  return known;
}

type Option = { key: string; value: string; label: string; offset?: number; note: string; tag?: string };

const optionOf = (z: Zone, key = z.id, tag?: string): Option => ({ key, value: z.id, label: z.id, offset: z.offset, note: z.name, tag });

// TimeZoneField picks an IANA time zone from the standard list, searched by
// its name, city, Chinese name or offset; "" follows the server's zone.
export function TimeZoneField({ id, value, onChange, server, label }: { id?: string; value: string; onChange: (v: string) => void; server?: string; label: string }) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  const here = Intl.DateTimeFormat().resolvedOptions().timeZone;
  // unsearched, the server's and this browser's come first, then every zone
  const { options, presets } = useMemo(() => {
    if (!open) return { options: [] as Option[], presets: 0 };
    const all = zones();
    const q = query.trim().toLowerCase().replace(/\s+/g, " ");
    if (q) return { options: all.filter((z) => z.words.includes(q)).map((z) => optionOf(z)), presets: 0 };
    const mine = all.find((z) => z.id === here);
    const top: Option[] = [{ key: "server", value: "", label: "跟随服务器", note: server ?? "" }, ...(mine ? [optionOf(mine, "here", "本机")] : [])];
    return { options: [...top, ...all.map((z) => optionOf(z))], presets: top.length };
  }, [open, query, here, server]);

  // opened, the list starts at what is picked; searched, at the first found
  useEffect(() => {
    if (!open) return;
    const i = query ? 0 : Math.max(0, options.findIndex((o) => o.value === value));
    setActive(i);
    requestAnimationFrame(() => list.current?.querySelector(`[data-index="${i}"]`)?.scrollIntoView({ block: "center" }));
    // only on opening and on a new search
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, query]);

  const move = (to: number) => {
    const i = Math.max(0, Math.min(options.length - 1, to));
    setActive(i);
    list.current?.querySelector(`[data-index="${i}"]`)?.scrollIntoView({ block: "nearest" });
  };
  const pick = (o: Option | undefined) => {
    if (!o) return;
    if (o.value !== value) onChange(o.value);
    setOpen(false);
  };
  const shown = value ? `${value} · ${offsetText(offsetOf(value))}` : `跟随服务器${server ? ` · ${server}` : ""}`;
  const listId = `${id ?? "tz"}-zones`;

  return (
    <Popover open={open} onOpenChange={(o) => { setOpen(o); if (!o) setQuery(""); }}>
      <PopoverTrigger asChild>
        <button
          id={id}
          type="button"
          aria-label={label}
          className="flex h-6 w-fit max-w-64 min-w-0 cursor-pointer items-center gap-1 rounded-md bg-pill pr-1.5 pl-[9px] text-xs whitespace-nowrap text-text-secondary transition-colors outline-none hover:bg-pill-hover hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11"
        >
          <span className="truncate">{shown}</span>
          <ChevronDown className="size-3 shrink-0 opacity-70" />
        </button>
      </PopoverTrigger>
      <PopoverContent align="end" className="flex w-[min(380px,calc(100vw-2rem))] flex-col p-0">
        <div className="relative border-b p-2">
          <Search className="pointer-events-none absolute top-1/2 left-4.5 size-3.5 -translate-y-1/2 text-text-faint" />
          <Input
            className="pl-8"
            placeholder="城市、时区或 UTC+8"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            autoFocus
            role="combobox"
            aria-label="查找时区"
            aria-expanded
            aria-controls={listId}
            aria-activedescendant={options[active] ? `${listId}-${active}` : undefined}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                move(active + (e.key === "ArrowDown" ? 1 : -1));
              } else if (e.key === "Enter") {
                e.preventDefault();
                pick(options[active]);
              }
            }}
          />
        </div>
        <div ref={list} id={listId} role="listbox" aria-label={label} className="max-h-72 overflow-y-auto overscroll-contain p-1">
          {options.map((o, i) => (
            <div key={o.key}>
              {presets > 0 && i === presets && <div className="mx-2 my-1 h-px bg-hairline" />}
              <div
                id={`${listId}-${i}`}
                data-index={i}
                role="option"
                aria-selected={o.value === value}
                onMouseMove={() => active !== i && setActive(i)}
                onClick={() => pick(o)}
                className={cn("flex min-h-7 cursor-pointer items-center gap-2.5 rounded-md px-2 py-1 text-ctl", i === active && "bg-accent")}
              >
                <span className="w-[62px] shrink-0 text-xs text-muted-foreground tabular-nums">{o.offset === undefined ? "" : offsetText(o.offset)}</span>
                <span className={cn("min-w-0 shrink-0 truncate", o.value === value && "text-primary")}>{o.label}</span>
                {o.tag && <span className="shrink-0 rounded-full px-1.5 text-[10.5px] leading-4 text-text-secondary ring-1 ring-border ring-inset">{o.tag}</span>}
                <span className="min-w-0 flex-1 truncate text-right text-xs text-muted-foreground">{o.note}</span>
                <Check className={cn("size-3.5 shrink-0 text-primary", o.value !== value && "invisible")} />
              </div>
            </div>
          ))}
          {options.length === 0 && <p className="py-6 text-center text-sm text-muted-foreground">没有匹配的时区</p>}
        </div>
      </PopoverContent>
    </Popover>
  );
}
