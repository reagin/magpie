import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark, type Status } from "@/components/status-mark";
import { Tag } from "@/components/list";
import type { TraceRoute, Weighed } from "@/api/trace.api";
import { cn } from "cn";
import { formatMoney, formatMs, formatTokens } from "@/utils/format";

const timeFmt = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });

function status(r: TraceRoute): Status {
  if (!r.done) return "warn";
  if (r.canceled) return "off";
  return r.error || (r.status ?? 0) >= 400 ? "fail" : "ok";
}

function entry(r: TraceRoute, id: string): Weighed | undefined {
  return r.order.find((w) => w.id === id);
}

// RouteRow is one request as the gateway routed it: who asked for what,
// where it went in the end, and how it went; open, each try in turn.
export function RouteRow({ route: r, open, onOpen }: { route: TraceRoute; open: boolean; onOpen: () => void }) {
  const last = r.tries.at(-1);
  const to = last ? entry(r, last.id) : undefined;
  const who = r.callerKeyName || r.clientName || r.agent;
  const st = status(r);
  return (
    <div>
      <div className="flex min-h-12 cursor-pointer items-center gap-3 py-[7px] pr-3 pl-3.5 hover:bg-surface-2" onClick={onOpen}>
        <StatusMark status={st} className={cn(st === "warn" && "animate-pulse")} />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 items-center gap-2">
            <button type="button" className="min-w-0 cursor-pointer truncate text-left font-mono text-xs font-medium outline-none focus-visible:underline" aria-expanded={open}>
              {r.model}
            </button>
            {r.group && <Tag>{r.group.name || r.group.id}</Tag>}
            {to && (
              <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
                <span className="text-text-faint">→</span>
                <ProviderIcon name={to.icon} className="size-3.5" />
                <span className="truncate">{to.name}</span>
                <span className="truncate font-mono text-2xs text-text-secondary">{last?.served || last?.model || to.model}</span>
              </span>
            )}
          </div>
          <div className="mt-px truncate text-sub text-muted-foreground tabular-nums">
            {timeFmt.format(new Date(r.time))} · {who}
            {r.tries.length > 1 && ` · 尝试 ${r.tries.length} 次`}
            {r.error && <span className="text-destructive"> · {r.error}</span>}
          </div>
        </div>
        <span className="w-16 shrink-0 text-right text-xs text-muted-foreground tabular-nums max-sm:hidden">{r.done ? formatMs(r.ms) : "进行中"}</span>
        <span className="w-16 shrink-0 text-right text-xs text-muted-foreground tabular-nums max-md:hidden">{r.tokens ? formatTokens(r.tokens) : "—"}</span>
        <span className="w-16 shrink-0 text-right text-xs tabular-nums max-md:hidden">{r.priced ? formatMoney(r.cost) : "—"}</span>
      </div>
      {open && (
        <div className="divide-y divide-hairline border-t border-hairline bg-surface-2">
          {r.tries.length === 0 && <p className="px-3.5 py-2.5 text-xs text-muted-foreground">还没有发出</p>}
          {r.tries.map((t, i) => {
            const w = entry(r, t.id);
            const bad = (t.status ?? 0) >= 400;
            return (
              <div key={`${t.id}-${i}`} className="flex min-h-9 items-center gap-3 py-1.5 pr-3 pl-9">
                <StatusMark status={!t.done ? "warn" : bad ? "fail" : "ok"} />
                <ProviderIcon name={w?.icon} className="size-4" />
                <span className="min-w-0 flex-1 truncate text-xs">
                  {w?.name ?? t.id}
                  {w?.user && <span className="text-muted-foreground"> · {w.user}</span>}
                  <span className="ml-2 font-mono text-2xs text-text-secondary">{t.served || t.model || w?.model}</span>
                </span>
                {t.entryWhy && <span className="max-w-60 truncate text-sub text-muted-foreground" title={t.entryWhy}>{t.entryWhy}</span>}
                <span className="w-10 shrink-0 text-right text-xs text-muted-foreground tabular-nums">{t.status || ""}</span>
                <span className="w-16 shrink-0 text-right text-xs text-muted-foreground tabular-nums">{t.done ? formatMs(t.ms) : "…"}</span>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
