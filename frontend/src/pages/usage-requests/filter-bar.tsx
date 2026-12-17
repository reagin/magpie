import { useEffect, useState, type ReactNode, type Ref } from "react";
import { ListFilter, X } from "lucide-react";
import type { Ledger } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "cn";
import { formatInt, formatSessionId } from "@/utils/format";
import type { requestsParams } from "@/utils/links";
import { purposeName } from "./purposes";

export type FilterKey = (typeof requestsParams)[number];
export type Filter = Partial<Record<FilterKey, string>>;

type Option = { id: string; name: string; icon?: string; calls?: number };

// the dimensions the menu picks from, each with what the period offers
function dimensions(l: Ledger | undefined): { key: FilterKey; label: string; options: Option[] }[] {
  if (!l) return [];
  const by = (k: string) => (l.by[k] ?? []).map((s) => ({ id: s.id, name: s.name || s.id, icon: s.icon, calls: s.calls }));
  const providerCalls = new Map((l.by.provider ?? []).map((s) => [s.id, s.calls]));
  const agentCalls = new Map((l.by.agent ?? []).map((s) => [s.id, s.calls]));
  return [
    { key: "provider" as const, label: "供应商", options: l.providers.map((p) => ({ id: p.id, name: p.name, icon: p.icon, calls: providerCalls.get(p.id) })) },
    { key: "model" as const, label: "模型", options: by("model") },
    { key: "agent" as const, label: "Agent", options: l.agents.map((a) => ({ id: a.id, name: a.name, icon: a.icon, calls: agentCalls.get(a.id) })) },
    { key: "callerKey" as const, label: "网关密钥", options: l.callerKeys.map((k) => ({ id: k.id, name: k.name || k.id, calls: k.calls })) },
    { key: "account" as const, label: "账号", options: l.accounts.map((a) => ({ id: a.id, name: a.name || a.id })) },
    { key: "purpose" as const, label: "用途", options: l.purposes.map((p) => ({ id: p, name: purposeName(p) })) },
  ].filter((d) => d.options.length > 0);
}

const chipLabel: Record<FilterKey, string> = {
  day: "日期",
  route: "路由",
  agent: "Agent",
  provider: "供应商",
  model: "模型",
  callerKey: "网关密钥",
  account: "账号",
  session: "会话",
  purpose: "用途",
  q: "查找",
};

// what a chip calls the value it keeps: its name where the period lists
// it, the id as it is where it does not
function valueName(k: FilterKey, v: string, l: Ledger | undefined): ReactNode {
  if (k === "day") {
    const [, m, d] = v.split("-");
    return m && d ? `${Number(m)}月${Number(d)}日` : v;
  }
  if (k === "route") return `#${v}`;
  if (k === "session") return formatSessionId(v);
  if (k === "purpose") return purposeName(v);
  const found = dimensions(l).find((d) => d.key === k)?.options.find((o) => o.id === v);
  return found?.name ?? v;
}

// pickedOf is the keys the filter holds, chips in the bar
export const pickedOf = (filter: Filter) => (Object.keys(chipLabel) as FilterKey[]).filter((k) => k !== "q" && filter[k]);

// fitKey is what of the filter decides the bar's width: whether it has a
// menu, and each chip as it reads
export const fitKey = (filter: Filter, l: Ledger | undefined) => [dimensions(l).length > 0, ...pickedOf(filter).map((k) => `${k}=${String(valueName(k, filter[k]!, l))}`)].join("|");

// FilterFit is how much of the filter a short bar shows: the menu's word,
// the chips' names, and how many chips before the rest fold into one,
// whose list is open or not as the bar keeps it
export type FilterFit = { word: boolean; names: boolean; shown: number; open: boolean; onOpen: (open: boolean) => void };

// a pick as a chip that takes itself off: its name (unless left out, then
// in its tooltip) and its value, cut past 256px with the whole on hover
function Chip({ k, v, ledger, names, onChange }: { k: FilterKey; v: string; ledger: Ledger | undefined; names: boolean; onChange: (k: FilterKey, v: string | null) => void }) {
  return (
    <span className="inline-flex h-6 max-w-64 min-w-0 shrink-0 items-center gap-1 rounded-full bg-primary-soft pr-0.5 pl-2.5 text-xs">
      {names && <span className="shrink-0 text-muted-foreground">{chipLabel[k]}</span>}
      <span className="min-w-0 truncate font-medium" title={names ? v : `${chipLabel[k]}：${v}`}>{valueName(k, v, ledger)}</span>
      <button type="button" aria-label={`不按${chipLabel[k]}筛选`} onClick={() => onChange(k, null)} className="grid size-5 shrink-0 cursor-pointer place-items-center rounded-full text-muted-foreground outline-none hover:bg-foreground/[.07] hover:text-foreground focus-visible:bg-foreground/[.07]">
        <X className="size-3" />
      </button>
    </span>
  );
}

// the picks a short bar has no room for, as one chip: "+n" after the
// chips shown, "n 个条件" in place of them all; it opens them as chips,
// each with its name, one under another
function MoreChips({ keys, all, filter, ledger, onChange, open, onOpen }: { keys: FilterKey[]; all: boolean; filter: Filter; ledger: Ledger | undefined; onChange: (k: FilterKey, v: string | null) => void; open: boolean; onOpen: (open: boolean) => void }) {
  const more = `另外 ${keys.length} 个筛选条件：${keys.map((k) => chipLabel[k]).join("、")}`;
  return (
    <Popover open={open} onOpenChange={onOpen}>
      <span className="inline-flex h-6 shrink-0 rounded-full bg-primary-soft pointer-coarse:h-10">
        <PopoverTrigger asChild>
          <button type="button" title={all ? undefined : more} aria-label={more} className="cursor-pointer rounded-full px-2.5 text-xs font-medium tabular-nums outline-none hover:bg-foreground/[.06] focus-visible:bg-foreground/[.06] data-[state=open]:bg-foreground/[.06]">
            {all ? `${keys.length} 个条件` : `+${keys.length}`}
          </button>
        </PopoverTrigger>
      </span>
      <PopoverContent align="start" className="flex w-auto max-w-80 flex-col items-start gap-1 p-1.5">
        {keys.map((k) => (
          <Chip key={k} k={k} v={filter[k]!} ledger={ledger} names onChange={onChange} />
        ))}
      </PopoverContent>
    </Popover>
  );
}

// FilterBar picks what the Requests page keeps beyond the period and the
// status: a menu by dimension, each with the period's choices and their
// calls, and the picks as chips that take themselves off, as much of them
// as the bar has room for (fit).
export function FilterBar({ filter, ledger, onChange, fit }: { filter: Filter; ledger: Ledger | undefined; onChange: (k: FilterKey, v: string | null) => void; fit: FilterFit }) {
  const dims = dimensions(ledger);
  const picked = pickedOf(filter);
  const shown = picked.slice(0, fit.shown);
  const folded = picked.slice(fit.shown);
  return (
    <>
      {dims.length > 0 && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" className="shrink-0" aria-label="筛选" title="筛选"><ListFilter />{fit.word && <span className="max-sm:hidden">筛选</span>}</Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="min-w-40">
            {dims.map((d) => (
              <DropdownMenuSub key={d.key}>
                <DropdownMenuSubTrigger hint={d.options.length}>{d.label}</DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="min-w-52">
                  <DropdownMenuRadioGroup value={filter[d.key] ?? ""} onValueChange={(v) => onChange(d.key, v || null)}>
                    <DropdownMenuRadioItem value="">{/^[A-Za-z]/.test(d.label) ? `全部 ${d.label}` : `全部${d.label}`}</DropdownMenuRadioItem>
                    {d.options.map((o) => (
                      <DropdownMenuRadioItem key={o.id} value={o.id} title={o.id}>
                        {o.icon && <ProviderIcon name={o.icon} className="size-3.5" />}
                        <span className="min-w-0 flex-1 truncate">{o.name}</span>
                        {o.calls !== undefined && <span className="pl-3 text-xs text-muted-foreground tabular-nums">{formatInt(o.calls)}</span>}
                      </DropdownMenuRadioItem>
                    ))}
                  </DropdownMenuRadioGroup>
                </DropdownMenuSubContent>
              </DropdownMenuSub>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      {shown.map((k) => (
        <Chip key={k} k={k} v={filter[k]!} ledger={ledger} names={fit.names} onChange={onChange} />
      ))}
      {folded.length > 0 && <MoreChips keys={folded} all={shown.length === 0} filter={filter} ledger={ledger} onChange={onChange} open={fit.open} onOpen={fit.onOpen} />}
    </>
  );
}

// SearchField is the ledger's search, applied a moment after typing stops
// or at once on Enter; Escape clears it.
export function SearchField({ value, onChange, className, ref }: { value: string; onChange: (v: string | null) => void; className?: string; ref?: Ref<HTMLInputElement> }) {
  const [text, setText] = useState(value);
  useEffect(() => setText(value), [value]);
  useEffect(() => {
    if (text.trim() === value) return;
    const t = setTimeout(() => onChange(text.trim() || null), 400);
    return () => clearTimeout(t);
  }, [text, value, onChange]);
  return (
    <Input
      ref={ref}
      type="search"
      className={cn("w-[200px] max-sm:flex-1", className)}
      placeholder="查找模型、供应商、会话"
      aria-label="查找请求"
      value={text}
      onChange={(e) => setText(e.target.value)}
      onKeyDown={(e) => {
        if (e.key === "Enter") onChange(text.trim() || null);
        if (e.key === "Escape" && text) { e.preventDefault(); setText(""); onChange(null); }
      }}
    />
  );
}
