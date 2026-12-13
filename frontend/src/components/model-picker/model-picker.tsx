import { useMemo, useState, type ReactNode } from "react";
import { Search } from "lucide-react";
import type { ModelRef } from "@/api/groups.api";
import { ProviderIcon } from "@/components/provider-icon";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";

// ModelPicker offers the models magpie routes to, searched by name, id or
// provider, and gives the one picked to onPick.
export function ModelPicker({ models, onPick, exclude, children }: { models: ModelRef[]; onPick: (m: ModelRef) => void; exclude?: string[]; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    return models
      .filter((m) => !exclude?.includes(m.id))
      .filter((m) => !q || `${m.name} ${m.id} ${m.providerName}`.toLowerCase().includes(q))
      .slice(0, 200);
  }, [models, query, exclude]);
  return (
    <Popover open={open} onOpenChange={(o) => { setOpen(o); if (!o) setQuery(""); }}>
      <PopoverTrigger asChild>{children}</PopoverTrigger>
      <PopoverContent align="end" className="w-[min(380px,calc(100vw-2rem))] p-0">
        <div className="relative border-b p-2">
          <Search className="pointer-events-none absolute top-1/2 left-4.5 size-4 -translate-y-1/2 text-text-faint" />
          <Input className="pl-8" placeholder="搜索模型" value={query} onChange={(e) => setQuery(e.target.value)} autoFocus aria-label="搜索模型" />
        </div>
        <div className="max-h-72 overflow-y-auto py-1" role="listbox">
          {shown.map((m) => (
            <button
              key={m.id}
              type="button"
              role="option"
              aria-selected={false}
              className="flex min-h-7 w-full cursor-pointer items-center gap-2.5 px-3 py-1 text-left text-ctl outline-none hover:bg-accent focus-visible:bg-accent"
              onClick={() => { onPick(m); setOpen(false); setQuery(""); }}
            >
              <ProviderIcon name={m.icon} className="size-4" />
              <span className="min-w-0 flex-1 truncate" title={m.id}>{m.name || m.id}</span>
              <span className="max-w-32 shrink-0 truncate text-xs text-muted-foreground">{m.providerName}</span>
            </button>
          ))}
          {shown.length === 0 && <p className="py-6 text-center text-sm text-muted-foreground">没有匹配的模型</p>}
        </div>
      </PopoverContent>
    </Popover>
  );
}
