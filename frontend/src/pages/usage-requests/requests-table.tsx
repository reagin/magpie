import { Fragment, useMemo, useState } from "react";
import { ArrowDown, ArrowUp } from "lucide-react";
import type { Named, RequestRow } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark } from "@/components/status-mark";
import { cn } from "cn";
import { formatDateTime, formatMoney, formatMs, formatTokens } from "@/utils/format";

const failed = (r: RequestRow) => !r.canceled && (!!r.err || r.status >= 400);
const asked = (r: RequestRow) => r.req || r.model || r.ep || "";

const sameDay = (t: string) => new Date(t).toDateString() === new Date().toDateString();
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dayClock = new Intl.DateTimeFormat("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
// today's calls by their time, older ones by their day too
const whenOf = (t: string) => (sameDay(t) ? clock : dayClock).format(new Date(t));

// what became of it, in a few words
function resultOf(r: RequestRow) {
  if (r.canceled) return `${r.status || 499} · 已取消`;
  const tries = r.tries && r.tries > 1 ? ` · ${r.tries} 次尝试` : "";
  if (failed(r)) return `${r.status || "—"} · 失败${tries}`;
  return `${r.status || 200}${tries}`;
}

// The columns drop by the table's own width: the agent first, then the
// provider and time taken, then the token counts; each grid lists the
// columns shown at its width, in the cells' order.
const grid = "grid grid-cols-[12px_4.5rem_minmax(0,1fr)_5.5rem] @xl:grid-cols-[12px_6rem_minmax(0,1fr)_4rem_4rem_9rem] @3xl:grid-cols-[12px_6rem_minmax(0,1fr)_8rem_4rem_4rem_4.5rem_9rem] @5xl:grid-cols-[12px_6rem_8rem_minmax(0,1fr)_8rem_4rem_4rem_4.5rem_9rem]";
// shown as flex boxes at their width, none below it
const cell = { agent: "hidden @5xl:flex", provider: "hidden @3xl:flex", tokens: "hidden @xl:flex", ms: "hidden @3xl:flex" };
const shown = (c: Col) => c.className ?? "flex";

type Col = { key: string; label: string; className?: string; right?: boolean; value: (r: RequestRow) => string | number };
const cols: Col[] = [
  { key: "t", label: "时间", value: (r) => r.t },
  { key: "agent", label: "Agent", className: cell.agent, value: (r) => r.callerKeyName || r.agentName },
  { key: "model", label: "模型", value: asked },
  { key: "provider", label: "供应商", className: cell.provider, value: (r) => r.providerName || r.provider },
  { key: "in", label: "输入", className: cell.tokens, right: true, value: (r) => r.in },
  { key: "out", label: "输出", className: cell.tokens, right: true, value: (r) => r.out },
  { key: "ms", label: "耗时", className: cell.ms, right: true, value: (r) => r.ms },
  { key: "status", label: "状态", right: true, value: (r) => r.status },
];

// the row's whole story, under it while it is open
function Details({ r, icon }: { r: RequestRow; icon?: string }) {
  const items: [string, React.ReactNode][] = [
    ["时间", formatDateTime(r.t)],
    ["Agent", [r.agentName || r.agent, r.callerKeyName && `网关密钥 ${r.callerKeyName}`].filter(Boolean).join(" · ") || "—"],
    ["请求模型", <span className="font-mono">{asked(r) || "—"}</span>],
    ["实际模型", <span className="font-mono">{r.served || r.model || "—"}</span>],
    ["供应商", <span className="flex min-w-0 items-center gap-1.5"><ProviderIcon name={icon} className="size-3.5" />{[r.providerName || r.provider, r.host].filter(Boolean).join(" · ")}</span>],
    ["接口", <span className="font-mono">{r.ep || "—"}</span>],
    ["Token", `输入 ${formatTokens(r.in)} · 输出 ${formatTokens(r.out)} · 缓存读取 ${formatTokens(r.cache_read)}${r.cache_write ? ` · 缓存写入 ${formatTokens(r.cache_write)}` : ""}`],
    ["耗时", [formatMs(r.ms), r.ttft_ms ? `首字 ${formatMs(r.ttft_ms)}` : ""].filter(Boolean).join(" · ")],
    ["费用", r.priced ? formatMoney(r.cost) : "未计价"],
    ["状态", resultOf(r)],
  ];
  if (r.effort) items.splice(4, 0, ["推理强度", r.effort]);
  return (
    <div className="grid grid-cols-[5.5rem_minmax(0,1fr)] gap-x-3 gap-y-1.5 border-t border-hairline bg-surface-2/50 px-[34px] py-3 text-xs max-sm:px-3">
      {items.map(([k, v]) => (
        <Fragment key={k}>
          <span className="text-muted-foreground">{k}</span>
          <span className="min-w-0 break-words select-text">{v}</span>
        </Fragment>
      ))}
      {r.err && (
        <>
          <span className="text-muted-foreground">错误</span>
          <span className="max-h-24 min-w-0 overflow-y-auto font-mono break-words whitespace-pre-wrap text-destructive select-text">{r.err}</span>
        </>
      )}
    </div>
  );
}

// RequestsTable is the page of requests the ledger answered, newest
// first; a column's header sorts the page by it, and a row opens its
// details under it.
export function RequestsTable({ rows, providers }: { rows: RequestRow[]; providers: Named[] }) {
  const [sort, setSort] = useState<{ key: string; desc: boolean } | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const iconOf = useMemo(() => new Map(providers.map((p) => [p.id, p.icon])), [providers]);
  const sorted = useMemo(() => {
    if (!sort) return rows;
    const col = cols.find((c) => c.key === sort.key)!;
    return [...rows].sort((a, b) => {
      const x = col.value(a), y = col.value(b);
      const c = x < y ? -1 : x > y ? 1 : 0;
      return sort.desc ? -c : c;
    });
  }, [rows, sort]);
  const cycle = (key: string) => setSort((s) => (s?.key !== key ? { key, desc: true } : s.desc ? { key, desc: false } : null));
  return (
    <div className="@container flex min-h-0 flex-1 flex-col">
      <div className={cn(grid, "h-8 shrink-0 items-center gap-x-3 border-b border-hairline px-3 text-2xs font-semibold tracking-[.05em] text-muted-foreground")} role="row">
        <span />
        {cols.map((c) => (
          <button key={c.key} type="button" onClick={() => cycle(c.key)} aria-sort={sort?.key === c.key ? (sort.desc ? "descending" : "ascending") : "none"} className={cn("min-w-0 cursor-pointer items-center gap-1 whitespace-nowrap outline-none hover:text-foreground focus-visible:underline", c.right && "justify-end", shown(c))}>
            {c.label}
            {sort?.key === c.key && (sort.desc ? <ArrowDown className="size-3" /> : <ArrowUp className="size-3" />)}
          </button>
        ))}
      </div>
      <div className="min-h-0 flex-1 divide-y divide-hairline overflow-y-auto">
        {sorted.map((r, i) => {
          const id = `${r.route_id ?? r.t}-${i}`;
          const icon = iconOf.get(r.provider);
          const served = r.served && r.served !== asked(r) && r.served !== asked(r).split("/").pop() ? r.served : "";
          return (
            <div key={id}>
              <button type="button" aria-expanded={open === id} onClick={() => setOpen(open === id ? null : id)} className={cn(grid, "min-h-9 w-full cursor-pointer items-center gap-x-3 px-3 text-left outline-none hover:bg-surface-2 focus-visible:bg-surface-2 pointer-coarse:min-h-11", open === id && "bg-surface-2")}>
                <span className="flex w-3 justify-center">
                  <StatusMark status={r.canceled ? "off" : failed(r) ? "fail" : "ok"} />
                </span>
                <span className="truncate text-xs text-muted-foreground tabular-nums">{whenOf(r.t)}</span>
                <span className={cn("min-w-0 items-center gap-1.5 text-xs", cell.agent)}>
                  <ProviderIcon name={r.icon} className="size-3.5" />
                  <span className="truncate">{r.callerKeyName || r.agentName || r.agent || "—"}</span>
                </span>
                <span className="min-w-0 truncate font-mono text-xs" title={[asked(r), served].filter(Boolean).join(" → ")}>
                  {asked(r) || "—"}
                  {served && <span className="text-text-faint"> → {served}</span>}
                </span>
                <span className={cn("min-w-0 items-center gap-1.5 text-xs", cell.provider)}>
                  <ProviderIcon name={icon} className="size-3.5" />
                  <span className="truncate">{r.providerName || r.provider}</span>
                </span>
                <span className={cn("justify-end text-xs tabular-nums", cell.tokens)}>{formatTokens(r.in)}</span>
                <span className={cn("justify-end text-xs tabular-nums", cell.tokens)}>{formatTokens(r.out)}</span>
                <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.ms)}>{formatMs(r.ms)}</span>
                <span className={cn("truncate text-right text-xs tabular-nums", failed(r) ? "text-destructive" : "text-muted-foreground")} title={r.err || undefined}>{resultOf(r)}</span>
              </button>
              {open === id && <Details r={r} icon={icon} />}
            </div>
          );
        })}
      </div>
    </div>
  );
}
