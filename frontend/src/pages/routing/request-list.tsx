import { useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Activity } from "lucide-react";
import type { Trace, TraceRoute } from "@/api/trace.api";
import { ProviderIcon } from "@/components/provider-icon";
import { SectionLabel } from "@/components/list";
import { RegionEmpty, RegionLoading } from "@/components/region-state";
import { agentOf, failWord, seatOf, stateOf, who, type RouteState } from "@/components/route";
import { StatusMark, type Status } from "@/components/status-mark";
import { routedHint } from "@/constants/counts";
import { Input } from "@/components/ui/input";
import { cn } from "cn";
import { formatInt, formatMs, formatTokens } from "@/utils/format";
import type { Arrive } from "@/hooks/use-arrive";

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });

// who a request went to: the one that answered or is answering, or why
// it failed, with that one's icon
function endOf(r: TraceRoute): { said: string; title?: string; icon?: string } {
  const last = r.tries.at(-1);
  const st = stateOf(r);
  if (st === "bad") {
    const said = last ? failWord(last.fail ?? r.fail, last.rest) : r.error || "";
    const w = last && seatOf(r, last);
    return { said: w ? `${who(w)} · ${said}` : said, icon: w?.icon };
  }
  const w = last && seatOf(r, last);
  if (!w) return { said: st === "wait" ? "等待路由" : "—" };
  return { said: who(w), title: `${who(w)} · ${last.served || last.model || w.model}`, icon: w.icon };
}

// what became of a request, in the Requests page's words: done, failed
// with its status, turned away by the gateway with no one asked, canceled
// or still going, and its tries
function resultOf(r: TraceRoute): string {
  const tries = r.tries.length > 1 ? ` · ${r.tries.length} 次` : "";
  switch (stateOf(r)) {
    case "wait":
      return `进行中${tries}`;
    case "off":
      return `已取消${tries}`;
    case "bad":
      return `${r.status ?? r.tries.at(-1)?.status ?? "—"} ${r.tries.length ? "失败" : "网关拒绝"}${tries}`;
    default:
      return `成功${tries}`;
  }
}

const markOf: Record<RouteState, Status> = { ok: "ok", bad: "fail", off: "off", wait: "warn" };

// The columns drop by the list's own width, as the Requests page's do:
// the first token and tokens, then who answered and the time taken
const grid = "grid grid-cols-[12px_4.5rem_minmax(0,1fr)_5rem] @xl:grid-cols-[12px_4.5rem_minmax(0,1fr)_minmax(0,1fr)_3.5rem_5rem] @3xl:grid-cols-[12px_4.5rem_minmax(0,1fr)_minmax(0,1fr)_4rem_3.5rem_3.5rem_5rem]";
const cell = { end: "hidden @xl:flex", ms: "hidden @xl:flex", tokens: "hidden @3xl:flex", ttft: "hidden @3xl:flex" };
const cols: { key: string; label: string; className?: string; right?: boolean }[] = [
  { key: "t", label: "时间" },
  { key: "model", label: "模型" },
  { key: "end", label: "供应商", className: cell.end },
  { key: "tokens", label: "Token", className: cell.tokens, right: true },
  { key: "ttft", label: "首字", className: cell.ttft, right: true },
  { key: "ms", label: "耗时", className: cell.ms, right: true },
  { key: "status", label: "状态", right: true },
];

// the words a request is found by: its model, agent, key, client and
// the ones weighed for it
const wordsOf = (r: TraceRoute) => [r.model, r.served, r.agentName, r.callerKeyName, r.clientName, r.provider, ...r.order.map(who)].filter(Boolean).join(" ").toLowerCase();

// RequestList is every request the gateway keeps, or a past day's,
// newest first, in the Requests page's columns and words, narrowed by
// what is typed and to those that failed: a row picks its request into
// the stage, the picked one again goes back. Its title, counts and search
// are a line over its box, as the page's other section labels; the box
// keeps its height, reading in place (loading), and is one Tab stop,
// moved through with the arrow keys. It lays itself out by its own width:
// its columns give way as the Requests page's do, and its line keeps one
// line, giving up the retry count, then the words of its counts and its
// count, and the search's width.
export function RequestList({ routes: all, picked, onPick, arrive, aside, totals, loading }: { routes: TraceRoute[]; picked: number | null; onPick: (id: number | null) => void; arrive: Arrive; aside: string; totals: Trace["totals"] | null; loading?: boolean }) {
  const [q, setQ] = useState("");
  const [failed, setFailed] = useState(false);
  const words = q.trim().toLowerCase();
  const routes = all.filter((r) => (!words || wordsOf(r).includes(words)) && (!failed || stateOf(r) === "bad"));
  const narrowed = !!words || failed;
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
    const on = r.id === picked;
    const ttft = st === "ok" ? r.tries.at(-1)?.ttft : undefined;
    return (
      <button
        key={r.id}
        ref={arrive(String(r.id))}
        type="button"
        data-req=""
        tabIndex={r.id === focusable ? 0 : -1}
        aria-pressed={on}
        onClick={() => onPick(on ? null : r.id)}
        className={cn(grid, "min-h-9 shrink-0 cursor-pointer items-center gap-x-2.5 rounded-md px-2 text-left text-xs outline-none hover:bg-surface-2 focus-visible:bg-surface-2 pointer-coarse:min-h-11", on && "bg-primary-soft hover:bg-primary-soft")}
      >
        <span className="flex w-3 justify-center">
          <StatusMark status={markOf[st]} className={cn(st === "wait" && "animate-pulse")} />
        </span>
        <span className="truncate text-muted-foreground tabular-nums">{clock.format(new Date(r.time))}</span>
        <span className="flex min-w-0 items-center gap-1.5" title={[agentOf(r), r.model].join(" · ")}>
          <ProviderIcon name={r.agentIcon} className="size-3.5" />
          <span className="truncate font-mono">{r.model}</span>
        </span>
        <span className={cn("min-w-0 items-center gap-1.5", cell.end, st === "bad" && "text-destructive")} title={end.title ?? end.said}>
          {end.icon && <ProviderIcon name={end.icon} className="size-3.5" />}
          <span className="truncate">{end.said}</span>
        </span>
        <span className={cn("justify-end tabular-nums", cell.tokens)}>{r.done && r.tokens ? formatTokens(r.tokens) : "—"}</span>
        <span className={cn("justify-end text-muted-foreground tabular-nums", cell.ttft)}>{ttft ? formatMs(ttft) : "—"}</span>
        <span className={cn("justify-end text-muted-foreground tabular-nums", cell.ms)}>{r.done && r.ms ? formatMs(r.ms) : "—"}</span>
        <span className={cn("truncate text-right tabular-nums", st === "bad" ? "text-destructive" : "text-muted-foreground")} title={[r.status ? `HTTP ${r.status}` : "", r.error].filter(Boolean).join(" · ") || undefined}>{resultOf(r)}</span>
      </button>
    );
  };
  return (
    <div className="@container flex min-w-0 flex-col gap-1.5">
      <SectionLabel
        className="min-h-7"
        aside={
          <div className="flex min-w-0 flex-1 items-center gap-2">
            <span className="min-w-0 truncate text-2xs text-text-faint tabular-nums @max-lg:shrink-0 @max-md:hidden" title={routedHint}>
              {narrowed ? `${formatInt(routes.length)} / ${formatInt(all.length)} 个` : <><span className="@max-lg:hidden">{aside}</span><span className="@lg:hidden">{formatInt(all.length)} 个</span></>}
            </span>
            {totals && totals.rerouted > 0 && <span className="shrink-0 text-2xs text-muted-foreground tabular-nums @max-3xl:hidden">重试过 {formatInt(totals.rerouted)}</span>}
            {totals && totals.errors > 0 && (
              <button
                type="button"
                aria-pressed={failed}
                aria-label={`只看失败的 ${formatInt(totals.errors)} 个`}
                onClick={() => setFailed(!failed)}
                className={cn("h-[22px] shrink-0 cursor-pointer rounded-md px-2 text-2xs whitespace-nowrap text-destructive tabular-nums outline-none hover:bg-pill focus-visible:ring-1 focus-visible:ring-primary", failed && "bg-primary-soft hover:bg-primary-soft")}
              >
                失败 {formatInt(totals.errors)}
              </button>
            )}
            <span className="min-w-0 flex-1" />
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
        }
      >
        请求
      </SectionLabel>
      <section className="flex flex-col overflow-hidden rounded-card border bg-card" aria-label="请求">
      <div className={cn(grid, "h-8 shrink-0 items-center gap-x-2.5 border-b border-hairline px-3 text-2xs font-semibold tracking-[.05em] text-muted-foreground")} aria-hidden>
        <span />
        {cols.map((c) => (
          <span key={c.key} className={cn("min-w-0 items-center whitespace-nowrap", c.right && "justify-end", c.className ?? "flex")}>{c.label}</span>
        ))}
      </div>
      <div className="flex h-[420px] flex-col">
        {loading ? (
          <RegionLoading />
        ) : routes.length === 0 ? (
          <RegionEmpty icon={Activity} title={narrowed ? "没有符合的请求" : "还没有请求"} />
        ) : (
          <div ref={box} className="flex min-h-0 flex-1 flex-col overflow-y-auto p-1" onKeyDown={move}>
            {routes.map(row)}
          </div>
        )}
      </div>
      </section>
    </div>
  );
}
