import { useRef, useState, type KeyboardEvent } from "react";
import { Activity, X } from "lucide-react";
import type { Trace, TraceRoute } from "@/api/trace.api";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty } from "@/components/region-state";
import { Input } from "@/components/ui/input";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatMs, formatTokens } from "@/utils/format";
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
// first token and speed, tokens, cache hits and cost
function metaOf(r: TraceRoute, money: (usd: number) => string): string {
  const out: string[] = [];
  if (r.tries.length > 1) out.push(`${r.tries.length} 次尝试`);
  if (!r.done) return out.join(" · ");
  const st = stateOf(r);
  if (r.ms) out.push(formatMs(r.ms));
  if (st === "ok") {
    const first = r.tries.at(-1)?.ttft;
    if (first) out.push(`首字 ${formatMs(first)}`);
    if (first && r.out && r.ms && r.ms > first) out.push(`${Math.round((r.out * 1000) / (r.ms - first))} tok/s`);
    if (r.tokens) out.push(`${formatTokens(r.tokens)} token`);
    const { prompt, read } = promptOf(r);
    if (prompt) out.push(`缓存 ${hitPct(read / prompt)}`);
    if (r.priced && r.cost) out.push(money(r.cost));
  }
  return out.join(" · ");
}

// the words a request is found by: its model, agent, key, client and
// the ones weighed for it
const wordsOf = (r: TraceRoute) => [r.model, r.served, r.agentName, r.callerKeyName, r.clientName, r.provider, ...r.order.map(who)].filter(Boolean).join(" ").toLowerCase();

// RequestList is every request the gateway keeps, or a past day's,
// newest first, narrowed by what is typed: a row picks its request into
// the stage, the picked one again goes back. The list is one Tab stop,
// moved through with the arrow keys.
export function RequestList({ routes: all, picked, onPick, arrive, aside, totals, onLastFailed }: { routes: TraceRoute[]; picked: number | null; onPick: (id: number | null) => void; arrive: Arrive; aside: string; totals: Trace["totals"] | null; onLastFailed?: () => void }) {
  const money = useMoney();
  const [q, setQ] = useState("");
  const words = q.trim().toLowerCase();
  const routes = words ? all.filter((r) => wordsOf(r).includes(words)) : all;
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
    <section className="flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="text-sm font-semibold">请求</span>
        <span className="truncate text-2xs text-text-faint tabular-nums">{words ? `${formatInt(routes.length)} / ${formatInt(all.length)} 个` : aside}</span>
        {!words && totals && (totals.rerouted > 0 || totals.errors > 0) && (
          <span className="flex shrink-0 items-center gap-2 text-2xs text-muted-foreground tabular-nums">
            {totals.rerouted > 0 && <span>重试过 {formatInt(totals.rerouted)}</span>}
            {totals.errors > 0 &&
              (onLastFailed ? (
                <button type="button" className="cursor-pointer text-destructive outline-none hover:underline focus-visible:underline" onClick={onLastFailed}>
                  Agent 收到错误 {formatInt(totals.errors)}
                </button>
              ) : (
                <span className="text-destructive">Agent 收到错误 {formatInt(totals.errors)}</span>
              ))}
          </span>
        )}
        <span className="flex-1" />
        <Input
          type="search"
          className="w-[200px] max-sm:w-36"
          placeholder="查找模型、Agent、账号"
          aria-label="查找请求"
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape" && q) {
              e.preventDefault();
              setQ("");
            }
          }}
        />
      </div>
      <div>
        {routes.length === 0 ? (
          <RegionEmpty icon={Activity} title={words ? "没有符合的请求" : "还没有请求经过网关"} className="py-10" />
        ) : (
          <div ref={box} className="flex max-h-[420px] flex-col overflow-y-auto p-1" onKeyDown={move}>
            {routes.map((r) => {
              const st = stateOf(r);
              const end = endOf(r);
              const meta = metaOf(r, money);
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
      </div>
    </section>
  );
}
