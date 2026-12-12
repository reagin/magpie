import { useRef, type KeyboardEvent } from "react";
import { Activity, X } from "lucide-react";
import type { TraceRoute } from "@/api/trace.api";
import { List, SectionLabel } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty } from "@/components/region-state";
import { cn } from "cn";
import { formatMs, formatTokens } from "@/utils/format";
import type { Arrive } from "@/hooks/use-arrive";
import { failWord, hitPct, promptOf, seatOf, stateOf, who } from "./explain";

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });

// where a request ended: who answered and with which model, or how it failed
function endOf(r: TraceRoute): { said: string; icon?: string } {
  const last = r.tries.at(-1);
  const st = stateOf(r);
  if (st === "off") return { said: `${r.status ?? 499} · 已取消` };
  if (st === "bad") return { said: last ? `${last.status ?? r.status ?? ""} · ${failWord(last.fail ?? r.fail, last.rest)}`.replace(/^ · /, "") : r.error || "失败" };
  const w = last && seatOf(r, last);
  if (!w) return { said: st === "wait" ? "等待路由" : "" };
  return { said: `${who(w)} · ${last.served || last.model || w.model}`, icon: w.icon };
}

// what a request's row says at its end: how many tries, how long, its
// first token, tokens and cache hits
function metaOf(r: TraceRoute): string {
  const out: string[] = [];
  if (r.tries.length > 1) out.push(`${r.tries.length} 次尝试`);
  if (!r.done) return out.join(" · ");
  const st = stateOf(r);
  if (r.ms) out.push(formatMs(r.ms));
  if (st === "ok") {
    const first = r.tries.at(-1)?.ttft;
    if (first) out.push(`首字耗时 ${formatMs(first)}`);
    if (r.tokens) out.push(`${formatTokens(r.tokens)} token`);
    const { prompt, read } = promptOf(r);
    if (prompt) out.push(`缓存 ${hitPct(read / prompt)}`);
  }
  return out.join(" · ");
}

// RequestList is every request the gateway keeps, newest first: a row
// picks its request into the stage, the picked one again goes back to
// live. The list is one Tab stop, moved through with the arrow keys.
export function RequestList({ routes, picked, onPick, arrive }: { routes: TraceRoute[]; picked: number | null; onPick: (id: number | null) => void; arrive: Arrive }) {
  const box = useRef<HTMLDivElement>(null);
  const focusable = picked !== null && routes.some((r) => r.id === picked) ? picked : routes[0]?.id;
  const move = (e: KeyboardEvent) => {
    const rows = [...(box.current?.querySelectorAll<HTMLButtonElement>("button[data-req]") ?? [])];
    const i = rows.indexOf(document.activeElement as HTMLButtonElement);
    const to = e.key === "ArrowDown" ? i + 1 : e.key === "ArrowUp" ? i - 1 : e.key === "Home" ? 0 : e.key === "End" ? rows.length - 1 : null;
    if (to === null || i < 0) return;
    e.preventDefault();
    rows[Math.max(0, Math.min(rows.length - 1, to))]?.focus();
  };
  return (
    <section className="flex flex-col gap-1.5">
      <SectionLabel aside={<span className="text-sub text-muted-foreground tabular-nums">网关保留的最近 {routes.length} 个</span>}>请求</SectionLabel>
      <List>
        {routes.length === 0 ? (
          <RegionEmpty icon={Activity} title="还没有请求经过网关" className="py-10" />
        ) : (
          <div ref={box} className="flex max-h-[420px] flex-col overflow-y-auto p-1" onKeyDown={move}>
            {routes.map((r) => {
              const st = stateOf(r);
              const end = endOf(r);
              const meta = metaOf(r);
              const on = r.id === picked;
              return (
                <button
                  key={r.id}
                  ref={arrive(String(r.id))}
                  type="button"
                  data-req=""
                  tabIndex={r.id === focusable ? 0 : -1}
                  aria-pressed={on}
                  onClick={() => onPick(on ? null : r.id)}
                  className={cn(
                    "grid shrink-0 cursor-pointer grid-cols-[auto_fit-content(32%)_minmax(min(14em,30%),1fr)_fit-content(40%)] items-center gap-x-3 rounded-md px-2 py-1.5 pointer-coarse:min-h-11 text-left text-xs text-text-secondary outline-none hover:bg-surface-2 focus-visible:bg-surface-2 max-sm:grid-cols-[auto_minmax(0,1fr)_minmax(0,1fr)]",
                    on && "bg-primary-soft text-foreground hover:bg-primary-soft",
                  )}
                >
                  <span className="text-muted-foreground tabular-nums">{clock.format(new Date(r.time))}</span>
                  <span className="flex min-w-0 items-center gap-1.5">
                    <ProviderIcon name={r.agentIcon} className="size-3.5" />
                    <span className="truncate" title={r.model}>{r.model}</span>
                  </span>
                  <span className={cn("flex min-w-0 items-center gap-1.5", st === "bad" ? "text-destructive" : "text-foreground")}>
                    {st === "bad" ? (
                      <X className="size-2.5 shrink-0" strokeWidth={3.5} aria-hidden />
                    ) : (
                      <i aria-hidden className={cn("size-1.5 shrink-0 rounded-full", st === "ok" && "bg-success", st === "wait" && "animate-pulse bg-warning", st === "off" && "bg-text-faint")} />
                    )}
                    {end.icon && <ProviderIcon name={end.icon} className="size-3.5" />}
                    <span className="truncate" title={end.said}>{end.said}</span>
                  </span>
                  <span className="truncate text-right text-muted-foreground tabular-nums max-sm:hidden" title={meta}>{meta}</span>
                </button>
              );
            })}
          </div>
        )}
      </List>
    </section>
  );
}
