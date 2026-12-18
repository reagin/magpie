import { useMemo, type ReactNode, type Ref } from "react";
import type { Named, RequestRow } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark } from "@/components/status-mark";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatMs, formatPct, formatTokens } from "@/utils/format";
import { agentLine, asked, failed, hitOf, resultOf, servedOf, whenOf } from "./usage-requests.utils";

// The columns drop by the table's own width, the least read first: the
// cost, then the agent, then the first token and cache, then the
// provider, then the time taken, then the token counts; the model keeps
// room for a usual id at every step. Each grid lists the columns shown
// at its width, in the cells' order.
const grid =
  "grid grid-cols-[12px_4.5rem_minmax(0,1fr)_5.5rem] @xl:grid-cols-[12px_5rem_minmax(0,1fr)_3.5rem_3.5rem_7rem] @2xl:grid-cols-[12px_5rem_minmax(0,1fr)_3.5rem_3.5rem_4rem_7rem] @min-[45rem]:grid-cols-[12px_5rem_minmax(0,1fr)_5.5rem_3.5rem_3.5rem_4rem_7rem] @4xl:grid-cols-[12px_5rem_minmax(0,1fr)_6.5rem_3.5rem_3.5rem_3rem_4rem_4rem_7rem] @5xl:grid-cols-[12px_5rem_6.5rem_minmax(0,1fr)_6.5rem_3.5rem_3.5rem_3rem_4rem_4rem_7rem] @6xl:grid-cols-[12px_5rem_6.5rem_minmax(0,1fr)_6.5rem_3.5rem_3.5rem_3rem_4rem_4rem_4rem_7rem]";
// shown as flex boxes at their width, none below it
const cell = { agent: "hidden @5xl:flex", provider: "hidden @min-[45rem]:flex", tokens: "hidden @xl:flex", ms: "hidden @2xl:flex", cache: "hidden @4xl:flex", ttft: "hidden @4xl:flex", cost: "hidden @6xl:flex" };

type Col = { key: string; label: string; className?: string; right?: boolean };
const cols: Col[] = [
  { key: "t", label: "时间" },
  { key: "agent", label: "Agent", className: cell.agent },
  { key: "model", label: "模型" },
  { key: "provider", label: "供应商", className: cell.provider },
  { key: "in", label: "输入", className: cell.tokens, right: true },
  { key: "out", label: "输出", className: cell.tokens, right: true },
  { key: "cache", label: "缓存", className: cell.cache, right: true },
  { key: "ttft", label: "首字", className: cell.ttft, right: true },
  { key: "ms", label: "耗时", className: cell.ms, right: true },
  { key: "cost", label: "费用", className: cell.cost, right: true },
  { key: "status", label: "状态", right: true },
];
const shown = (c: Col) => c.className ?? "flex";

// rowKeys names each row by what stays the same as new calls come in
// above it, its route, time and request id, so the row opened keeps its name; a
// second row of the same name takes a count after it
export function rowKeys(rows: RequestRow[]): string[] {
  const seen = new Map<string, number>();
  return rows.map((r) => {
    const k = `${r.route_id ?? ""}-${r.t}-${r.rid ?? ""}`;
    const n = seen.get(k) ?? 0;
    seen.set(k, n + 1);
    return n ? `${k}-${n}` : k;
  });
}

// RequestsTable is the page of requests the ledger answered, newest
// first, as the server pages them; a row opens its request's details
// (RequestDetail) in the list's place, the last opened marked when the
// list comes back. The rows scroll in a region of their own (scroll), so
// the list keeps its place while the details are open. Its header stays
// while it reads, is empty or failed, the state (state) under it where
// the rows would be, so an empty table still says what it lists.
export function RequestsTable({ rows, providers, picked, onOpen, scroll, state }: { rows: RequestRow[]; providers: Named[]; picked: string | null; onOpen: (r: RequestRow, key: string) => void; scroll?: Ref<HTMLDivElement>; state?: ReactNode }) {
  const money = useMoney();
  const iconOf = useMemo(() => new Map(providers.map((p) => [p.id, p.icon])), [providers]);
  const keys = useMemo(() => rowKeys(rows), [rows]);
  return (
    <div className="@container flex min-h-0 flex-1 flex-col">
      <div className={cn(grid, "h-8 shrink-0 items-center gap-x-2.5 border-b border-hairline px-3 text-2xs font-semibold tracking-[.05em] text-muted-foreground")} aria-hidden>
        <span />
        {cols.map((c) => (
          <span key={c.key} className={cn("min-w-0 items-center whitespace-nowrap", c.right && "justify-end", shown(c))}>{c.label}</span>
        ))}
      </div>
      {state ?? (
      <div ref={scroll} className="min-h-0 flex-1 divide-y divide-hairline overflow-y-auto">
        {rows.map((r, i) => {
          const id = keys[i];
          const icon = iconOf.get(r.provider);
          const served = servedOf(r);
          const hit = hitOf(r);
          return (
            <button key={id} type="button" data-row={id} onClick={() => onOpen(r, id)} className={cn(grid, "min-h-9 w-full cursor-pointer items-center gap-x-2.5 px-3 text-left outline-none hover:bg-surface-2 focus-visible:bg-surface-2 pointer-coarse:min-h-11", picked === id && "bg-surface-2")}>
              <span className="flex w-3 justify-center">
                <StatusMark status={r.canceled ? "off" : failed(r) ? "fail" : "ok"} />
              </span>
              <span className="truncate text-xs text-muted-foreground tabular-nums">{whenOf(r.t)}</span>
              <span className={cn("min-w-0 items-center gap-1.5 text-xs", cell.agent)} title={agentLine(r)}>
                <ProviderIcon name={r.icon} className="size-3.5" />
                <span className="truncate">
                  {r.agentName || r.agent || "—"}
                  {r.callerKeyName && <span className="text-text-faint"> · {r.callerKeyName}</span>}
                </span>
              </span>
              <span className="min-w-0 truncate font-mono text-xs" title={[asked(r), served].filter(Boolean).join(" → ")}>
                {asked(r) || "—"}
                {served && <span className="text-text-faint"> → {served}</span>}
              </span>
              <span className={cn("min-w-0 items-center gap-1.5 text-xs", cell.provider)}>
                {r.providerName || r.provider ? (
                  <>
                    <ProviderIcon name={icon} className="size-3.5" />
                    <span className="truncate">{r.providerName || r.provider}</span>
                  </>
                ) : (
                  // a request the gateway turned away reached no provider
                  <span className="text-text-faint">—</span>
                )}
              </span>
              <span className={cn("justify-end text-xs tabular-nums", cell.tokens)}>{formatTokens(r.in)}</span>
              <span className={cn("justify-end text-xs tabular-nums", cell.tokens)}>{formatTokens(r.out)}</span>
              <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.cache)}>{hit === null || !r.in ? "—" : formatPct(hit)}</span>
              <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.ttft)}>{r.ttft_ms ? formatMs(r.ttft_ms) : "—"}</span>
              <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.ms)}>{formatMs(r.ms)}</span>
              <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.cost)}>{r.priced ? money(r.cost, r.provider) : "—"}</span>
              <span className={cn("truncate text-right text-xs tabular-nums", failed(r) ? "text-destructive" : "text-muted-foreground")} title={[r.status ? `HTTP ${r.status}` : "", r.err].filter(Boolean).join(" · ") || undefined}>{resultOf(r)}</span>
            </button>
          );
        })}
      </div>
      )}
    </div>
  );
}
