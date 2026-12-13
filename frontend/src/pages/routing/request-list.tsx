import { useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Activity, X } from "lucide-react";
import type { Trace, TraceRoute } from "@/api/trace.api";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty } from "@/components/region-state";
import { routedHint } from "@/constants/counts";
import { Segmented } from "@/components/segmented";
import { Input } from "@/components/ui/input";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatMs, formatPct, formatSessionId, formatTokens } from "@/utils/format";
import type { Arrive } from "@/hooks/use-arrive";
import { agentOf, failWord, promptOf, seatOf, stateOf, who } from "./explain";

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });

// where a request ended: who answered and with which model, or how it
// failed, and how many tries it took when more than one
function endOf(r: TraceRoute): { said: string; icon?: string } {
  const last = r.tries.at(-1);
  const st = stateOf(r);
  const tries = r.tries.length > 1 ? ` · ${r.tries.length} 次尝试` : "";
  if (st === "off") return { said: `${r.status ?? 499} · 已取消${tries}` };
  if (st === "bad") return { said: (last ? `${last.status ?? r.status ?? ""} · ${failWord(last.fail ?? r.fail, last.rest)}`.replace(/^ · /, "") : r.error || "失败") + tries };
  const w = last && seatOf(r, last);
  if (!w) return { said: st === "wait" ? `等待路由${tries}` : "" };
  return { said: `${who(w)} · ${last.served || last.model || w.model}${tries}`, icon: w.icon };
}

// what a request's row says at its end, each reading in a column of its
// own so they line up down the list: how long, its first token and
// speed, tokens, cache hits and cost. A column gives way as the list
// narrows, the least read first; the whole stays on the row's hover.
type Meta = { ms: string; first: string; speed: string; tokens: string; cache: string; cost: string };

function metaOf(r: TraceRoute, money: (usd: number) => string): Meta {
  const m: Meta = { ms: "", first: "", speed: "", tokens: "", cache: "", cost: "" };
  if (!r.done) return m;
  if (r.ms) m.ms = formatMs(r.ms);
  if (stateOf(r) === "ok") {
    const first = r.tries.at(-1)?.ttft;
    if (first) m.first = `首字 ${formatMs(first)}`;
    if (first && r.out && r.ms && r.ms > first) m.speed = `${Math.round((r.out * 1000) / (r.ms - first))} tok/s`;
    if (r.tokens) m.tokens = `${formatTokens(r.tokens)} token`;
    const { prompt, read } = promptOf(r);
    if (prompt) m.cache = `缓存 ${formatPct(read / prompt)}`;
    if (r.priced && r.cost) m.cost = money(r.cost);
  }
  return m;
}

const metaCols: { key: keyof Meta; className: string }[] = [
  { key: "ms", className: "w-14" },
  { key: "first", className: "w-[5.5rem] @max-3xl:hidden" },
  { key: "speed", className: "w-[4.5rem] @max-4xl:hidden" },
  { key: "tokens", className: "w-[5.5rem] @max-2xl:hidden" },
  { key: "cache", className: "w-[4.5rem] @max-4xl:hidden" },
  { key: "cost", className: "w-16 @max-4xl:hidden" },
];

// the words a request is found by: its model, agent, key, client and
// the ones weighed for it
const wordsOf = (r: TraceRoute) => [r.model, r.served, r.agentName, r.callerKeyName, r.clientName, r.provider, ...r.order.map(who)].filter(Boolean).join(" ").toLowerCase();

type By = "request" | "session" | "key";
type Group = { key: string; name: string; icon?: string; routes: TraceRoute[] };

// groupsOf puts the requests under their session or the gateway key they
// came with, each group where its newest request is, newest first
function groupsOf(routes: TraceRoute[], by: By): Group[] {
  const out = new Map<string, Group>();
  for (const r of routes) {
    const sess = r.session || r.conv || "";
    const key = by === "session" ? `${r.agent}\u0000${sess}` : r.callerKeyName ?? "";
    const name = by === "session" ? `${agentOf(r)}${sess ? ` · ${formatSessionId(sess)}` : " · 不属于会话"}` : r.callerKeyName || "未用网关密钥";
    const g = out.get(key) ?? { key, name, icon: by === "session" ? r.agentIcon : undefined, routes: [] };
    g.routes.push(r);
    out.set(key, g);
  }
  return [...out.values()];
}

// RequestList is every request the gateway keeps, or a past day's,
// newest first, one row each or under their session or gateway key,
// narrowed by what is typed and to those whose agent got an error: a row
// picks its request into the stage, the picked one again goes back. The
// list is one Tab stop, moved through with the arrow keys, in a region
// that keeps its height. It lays itself out by its own width: its bar
// keeps one line, giving up the retry count, then the words of its
// counts and the search's width, then its title.
export function RequestList({ routes: all, picked, onPick, arrive, aside, totals }: { routes: TraceRoute[]; picked: number | null; onPick: (id: number | null) => void; arrive: Arrive; aside: string; totals: Trace["totals"] | null }) {
  const money = useMoney();
  const [q, setQ] = useState("");
  const [failed, setFailed] = useState(false);
  const [by, setBy] = useState<By>("request");
  const words = q.trim().toLowerCase();
  const routes = all.filter((r) => (!words || wordsOf(r).includes(words)) && (!failed || stateOf(r) === "bad"));
  const narrowed = !!words || failed;
  const priced = all.some((r) => r.priced && r.cost);
  const keyed = all.some((r) => r.callerKeyName);
  const ways: { value: By; label: string }[] = [{ value: "request", label: "按请求" }, { value: "session", label: "按会话" }, ...(keyed ? [{ value: "key" as const, label: "按网关密钥" }] : [])];
  const groupBy = by === "key" && !keyed ? "request" : by;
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
  const row = (r: TraceRoute): ReactNode => {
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
          "grid shrink-0 cursor-pointer grid-cols-[auto_minmax(0,1fr)_minmax(0,1fr)] items-center gap-x-3 rounded-md px-2 py-1.5 pointer-coarse:min-h-11 text-left text-xs text-text-secondary outline-none hover:bg-surface-2 focus-visible:bg-surface-2 @xl:grid-cols-[auto_minmax(0,1fr)_minmax(0,1fr)_auto]",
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
        <span className="hidden items-center gap-x-2 text-muted-foreground tabular-nums @xl:flex" title={Object.values(meta).filter(Boolean).join(" · ") || undefined}>
          {metaCols.map((c) => (c.key !== "cost" || priced) && <span key={c.key} className={cn("shrink-0 truncate text-right", c.className)}>{meta[c.key]}</span>)}
        </span>
      </button>
    );
  };
  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card" aria-label="请求">
      <div className="flex h-11 shrink-0 items-center gap-2 border-b border-hairline px-3.5">
        <span className="shrink-0 text-sm font-semibold @max-sm:hidden">请求</span>
        <span className="min-w-0 truncate text-2xs text-text-faint tabular-nums @max-lg:shrink-0" title={routedHint}>
          {narrowed ? `${formatInt(routes.length)} / ${formatInt(all.length)} 个` : <><span className="@max-lg:hidden">{aside}</span><span className="@lg:hidden">{formatInt(all.length)} 个</span></>}
        </span>
        {totals && totals.rerouted > 0 && <span className="shrink-0 text-2xs text-muted-foreground tabular-nums @max-3xl:hidden">重试过 {formatInt(totals.rerouted)}</span>}
        {totals && totals.errors > 0 && (
          <button
            type="button"
            aria-pressed={failed}
            aria-label={`Agent 收到错误 ${formatInt(totals.errors)}`}
            onClick={() => setFailed(!failed)}
            className={cn("h-[22px] shrink-0 cursor-pointer rounded-md px-2 text-2xs whitespace-nowrap text-destructive tabular-nums outline-none hover:bg-surface-2 focus-visible:ring-1 focus-visible:ring-primary", failed && "bg-primary-soft hover:bg-primary-soft")}
          >
            <span className="@max-xl:hidden">Agent 收到</span>错误 {formatInt(totals.errors)}
          </button>
        )}
        <span className="min-w-0 flex-1" />
        <Segmented label="怎么列出请求" size="sm" value={groupBy} onChange={setBy} items={ways} />
        <Input
          type="search"
          className="w-[200px] min-w-16 shrink"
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
      <div className="flex h-[420px] flex-col">
        {routes.length === 0 ? (
          <RegionEmpty icon={Activity} title={narrowed ? "没有符合的请求" : "还没有请求经过网关"} className="py-0" />
        ) : (
          <div ref={box} className="flex min-h-0 flex-1 flex-col overflow-y-auto p-1" onKeyDown={move}>
            {groupBy === "request"
              ? routes.map(row)
              : groupsOf(routes, groupBy).map((g) => {
                  const bad = g.routes.filter((r) => stateOf(r) === "bad").length;
                  return (
                    <div key={g.key} role="group" aria-label={g.name} className="flex flex-col [&:not(:first-child)]:mt-1.5">
                      <div className="flex min-h-7 items-center gap-1.5 px-2 text-2xs text-muted-foreground">
                        {g.icon && <ProviderIcon name={g.icon} className="size-3.5" />}
                        <span className="truncate font-medium text-text-secondary">{g.name}</span>
                        <span className="shrink-0 tabular-nums">{formatInt(g.routes.length)} 个</span>
                        {bad > 0 && <span className="shrink-0 text-destructive tabular-nums">出错 {formatInt(bad)}</span>}
                      </div>
                      {g.routes.map(row)}
                    </div>
                  );
                })}
          </div>
        )}
      </div>
    </section>
  );
}
