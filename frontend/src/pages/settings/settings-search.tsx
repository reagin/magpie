import { useRef, useState } from "react";
import { Search } from "lucide-react";
import type { SettingsState } from "@/api/settings.api";
import { Input } from "@/components/ui/input";
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover";
import { cn } from "cn";
import { findSettings, type Found } from "./settings-index";

// SettingsSearch finds a setting in any section of the settings dialog by
// its name or what it is about, and hands the one picked on.
export function SettingsSearch({ st, onPick, className }: { st: SettingsState | undefined; onPick: (f: Found) => void; className?: string }) {
  const [query, setQuery] = useState("");
  const [at, setAt] = useState(0);
  const anchor = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  // what the list shows stays as it was while the list closes
  const [shown, setShown] = useState("");
  const typed = query.trim();
  if (typed && typed !== shown) setShown(typed);
  const hits = findSettings(shown, st).slice(0, 8);
  const open = typed.length > 0;
  const go = (f: Found) => {
    setQuery("");
    input.current?.blur();
    onPick(f);
  };
  return (
    // Escape while the list is open closes only the list: the dialog's
    // own Escape waits for an empty field
    <Popover open={open} onOpenChange={(o) => !o && setQuery("")}>
      <PopoverAnchor asChild>
        <div ref={anchor} className={cn("relative", className)}>
          <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-text-faint" />
          <Input
            ref={input}
            className="h-[27px] pl-8"
            placeholder="查找设置"
            aria-label="查找设置"
            role="combobox"
            aria-expanded={open}
            value={query}
            onChange={(e) => { setQuery(e.target.value); setAt(0); }}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") { e.preventDefault(); setAt((i) => Math.min(i + 1, hits.length - 1)); }
              else if (e.key === "ArrowUp") { e.preventDefault(); setAt((i) => Math.max(i - 1, 0)); }
              else if (e.key === "Enter" && hits[at]) go(hits[at]);
            }}
          />
        </div>
      </PopoverAnchor>
      <PopoverContent
        align="start"
        className="w-[min(280px,calc(100vw-2rem))] p-1"
        onOpenAutoFocus={(e) => e.preventDefault()}
        // typing on in the field keeps the list
        onInteractOutside={(e) => anchor.current?.contains(e.target as Node) && e.preventDefault()}
      >
        {hits.length ? (
          <div role="listbox" aria-label="找到的设置">
            {hits.map((f, i) => (
              <button
                key={`${f.href ?? f.section}/${f.label}`}
                type="button"
                role="option"
                aria-selected={i === at}
                className={cn("flex w-full cursor-pointer flex-col items-start rounded-sm px-2.5 py-1.5 text-left outline-none hover:bg-accent", i === at && "bg-accent")}
                onMouseEnter={() => setAt(i)}
                onClick={() => go(f)}
              >
                <span className="text-sm">{f.label}</span>
                <span className="text-sub text-muted-foreground">{f.group ? `${f.page} · ${f.group}` : f.page}</span>
              </button>
            ))}
          </div>
        ) : (
          <p className="px-2.5 py-3 text-center text-sub text-muted-foreground">没有和“{shown}”匹配的设置</p>
        )}
      </PopoverContent>
    </Popover>
  );
}
