import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { Search } from "lucide-react";
import { Input } from "@/components/ui/input";
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover";
import { useSettings } from "@/hooks/use-settings";
import { cn } from "cn";
import { findSettings, type Found } from "./settings-index";

// the row a search went to, brought into view and lit for a moment once
// its page shows it: a page still reading its settings is waited for, a
// moment at a time; the route's state is spent once it is lit, so going
// back here doesn't light it again
function useFoundRow() {
  const location = useLocation();
  const navigate = useNavigate();
  const found = (location.state as { find?: string } | null)?.find;
  useEffect(() => {
    if (!found) return;
    let tries = 0;
    let t = 0;
    const look = () => {
      const row = document.querySelector(`[data-setting="${CSS.escape(found)}"]`);
      if (!row && ++tries < 30) {
        t = window.setTimeout(look, 100);
        return;
      }
      if (row) {
        row.scrollIntoView({ block: "center", behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
        row.setAttribute("data-found", "");
        window.setTimeout(() => row.removeAttribute("data-found"), 1600);
      }
      navigate(location.pathname + location.search, { replace: true, state: null });
    };
    t = window.setTimeout(look, 60);
    return () => window.clearTimeout(t);
  }, [found, location.pathname, location.search, navigate]);
}

// SettingsSearch finds a setting on any of the settings pages by its name
// or what it is about, and goes to it.
export function SettingsSearch() {
  useFoundRow();
  const navigate = useNavigate();
  const [query, setQuery] = useState("");
  const [at, setAt] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  // what the list shows stays as it was while the list closes
  const [shown, setShown] = useState("");
  const typed = query.trim();
  if (typed && typed !== shown) setShown(typed);
  const st = useSettings().data;
  const hits = findSettings(shown, st).slice(0, 8);
  const open = typed.length > 0;
  const go = (f: Found) => {
    setQuery("");
    input.current?.blur();
    navigate(f.path, { state: { find: f.label } });
  };
  return (
    <Popover open={open} onOpenChange={(o) => !o && setQuery("")}>
      <PopoverAnchor asChild>
        <div className="relative w-[220px] max-sm:w-full">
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
              else if (e.key === "Escape") setQuery("");
            }}
          />
        </div>
      </PopoverAnchor>
      <PopoverContent align="end" className="w-[min(320px,calc(100vw-2rem))] p-1" onOpenAutoFocus={(e) => e.preventDefault()}>
        {hits.length ? (
          <div role="listbox" aria-label="找到的设置">
            {hits.map((f, i) => (
              <button
                key={`${f.path}/${f.label}`}
                type="button"
                role="option"
                aria-selected={i === at}
                className={cn("flex w-full cursor-pointer flex-col items-start rounded-sm px-2.5 py-1.5 text-left outline-none hover:bg-accent", i === at && "bg-accent")}
                onMouseEnter={() => setAt(i)}
                onClick={() => go(f)}
              >
                <span className="text-sm">{f.label}</span>
                <span className="text-sub text-muted-foreground">{f.page} · {f.section}</span>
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
