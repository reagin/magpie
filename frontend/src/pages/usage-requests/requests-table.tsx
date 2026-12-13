import { Fragment, useMemo, type ReactNode } from "react";
import { Link } from "react-router";
import { Route } from "lucide-react";
import { hitRate, type Named, type RequestRow } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark } from "@/components/status-mark";
import { TimeBar, type TimePart } from "@/components/time-bar";
import { Button } from "@/components/ui/button";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatBytes, formatDateTime, formatMs, formatPct, formatTokens } from "@/utils/format";
import { routeHref } from "@/utils/links";
import { purposeName } from "./purposes";

const failed = (r: RequestRow) => !r.canceled && (!!r.err || r.status >= 400);
const asked = (r: RequestRow) => r.req || r.model || r.ep || "";

const sameDay = (t: string) => new Date(t).toDateString() === new Date().toDateString();
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dayClock = new Intl.DateTimeFormat("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
// today's calls by their time, older ones by their day too
const whenOf = (t: string) => (sameDay(t) ? clock : dayClock).format(new Date(t));

// what became of it, in a few words that fit its column: done, failed
// with its status, or turned away by the gateway itself (no provider was
// asked, so no call: what the summary counts apart), and its tries
function resultOf(r: RequestRow) {
  const tries = r.tries && r.tries > 1 ? ` · ${r.tries} 次` : "";
  if (r.canceled) return `已取消${tries}`;
  if (failed(r)) return `${r.status || "—"} ${r.provider ? "失败" : "网关拒绝"}${tries}`;
  return `成功${tries}`;
}

// a call's own hit rate, of a vendor that counts its cache
const hitOf = (r: RequestRow) => (r.cache_unknown ? null : hitRate({ calls: 1, errors: 0, input: r.in, output: r.out, cache_read: r.cache_read, cache_write: r.cache_write ?? 0, reasoning: 0, cost: 0, unpriced: 0 }));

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
// above it, its route, time and request id, so an open row stays open; a
// second row of the same name takes a count after it
function rowKeys(rows: RequestRow[]): string[] {
  const seen = new Map<string, number>();
  return rows.map((r) => {
    const k = `${r.route_id ?? ""}-${r.t}-${r.rid ?? ""}`;
    const n = seen.get(k) ?? 0;
    seen.set(k, n + 1);
    return n ? `${k}-${n}` : k;
  });
}

// where the call's time went, from what its record kept: magpie's work
// and the masking in it, the failed tries before and the wait for a
// slot, getting the answering try out, the vendor's first token, and the
// writing of the rest; none where only the total is known
function timeOf(r: RequestRow): TimePart[] {
  const sent = r.sent_ms ?? 0;
  const own = r.own_ms ?? 0;
  if (!sent && !own) return [];
  const out: TimePart[] = [];
  const add = (who: TimePart["who"], label: string, ms: number) => {
    if (ms >= 0.1) out.push({ who, label, ms });
  };
  const masking = r.masking_ms ?? 0;
  add("magpie", "脱敏", masking);
  add("magpie", "magpie 内耗时", own - masking);
  add("magpie", "排队等空位", r.queued_ms ?? 0);
  add("vendor", "之前失败的尝试", r.retried_ms ?? 0);
  if (sent) add("net", "连接与发送", sent - own - (r.retried_ms ?? 0) - (r.queued_ms ?? 0));
  const ttft = r.ttft_ms ?? 0;
  if (ttft && sent) {
    add("vendor", "首字耗时", ttft - sent);
    add("vendor", "流式输出", r.ms - ttft);
  } else add("vendor", "供应商回复", r.ms - (sent || own));
  return out;
}

// the row's whole story, under it while it is open: who asked and how it
// went out, what it cost and carried, where its time went, and the
// places to look closer
function Details({ r, icon, onFilter }: { r: RequestRow; icon?: string; onFilter: (k: "q" | "model", v: string) => void }) {
  const money = useMoney();
  const hit = hitOf(r);
  const speed = r.ttft_ms && r.ms > r.ttft_ms && r.out ? (r.out * 1000) / (r.ms - r.ttft_ms) : null;
  const items: [string, ReactNode][] = [
    ["时间", formatDateTime(r.t)],
    ["Agent", [r.agentName || r.agent, r.callerKeyName && `网关密钥 ${r.callerKeyName}`].filter(Boolean).join(" · ") || "—"],
    ["来源", r.client_ip || "—"],
    ["用途", r.kind ? purposeName(`kind:${r.kind}`) : "对话"],
    ["请求模型", <span className="font-mono">{asked(r) || "—"}</span>],
    ["实际模型", <span className="font-mono">{[r.served || r.model || "—", r.wire && `发出为 ${r.wire}`, r.upstream && `由 ${r.upstream} 应答`].filter(Boolean).join(" · ")}</span>],
    ["供应商", <span className="flex min-w-0 items-center gap-1.5"><ProviderIcon name={icon} className="size-3.5" />{[r.providerName || r.provider, r.host].filter(Boolean).join(" · ")}</span>],
    ["密钥 / 账号", r.providerKeyName || r.providerAccount || "—"],
    ["接口", <span className="font-mono">{r.ep || "—"}</span>],
    ["Token", [`输入 ${formatTokens(r.in)}`, `输出 ${formatTokens(r.out)}`, r.reasoning ? `推理 ${formatTokens(r.reasoning)}` : "", `缓存读取 ${formatTokens(r.cache_read)}`, r.cache_write ? `缓存写入 ${formatTokens(r.cache_write)}` : ""].filter(Boolean).join(" · ")],
    ["缓存命中率", hit === null ? "—" : formatPct(hit)],
    ["耗时", [formatMs(r.ms), r.ttft_ms ? `首字 ${formatMs(r.ttft_ms)}` : "", speed ? `${Math.round(speed)} tok/s` : ""].filter(Boolean).join(" · ")],
    ["数据量", r.up_bytes || r.down_bytes ? [`上传 ${formatBytes(r.up_bytes)}`, r.up_parts?.system ? `系统提示词 ${formatBytes(r.up_parts.system)}` : "", r.up_parts?.tools ? `工具定义 ${formatBytes(r.up_parts.tools)}` : "", `下载 ${formatBytes(r.down_bytes)}`].filter(Boolean).join(" · ") : "—"],
    ["费用", r.priced ? money(r.cost, r.provider) : "未计价"],
    ["状态", [r.status ? `HTTP ${r.status}` : "", resultOf(r), r.stop && `结束原因 ${r.stop}`, r.err_type].filter(Boolean).join(" · ")],
  ];
  if (r.effort) items.splice(9, 0, ["推理强度", r.effort]);
  if (r.session) items.push(["会话", <span className="font-mono">{r.session}</span>]);
  if (r.rid) items.push(["请求 ID", <span className="font-mono">{r.rid}</span>]);
  const time = timeOf(r);
  return (
    <div className="flex flex-col gap-3 bg-surface-2 px-[34px] py-3 text-xs max-sm:px-3">
      <div className="grid grid-cols-[5.5rem_minmax(0,1fr)] gap-x-3 gap-y-1.5 @4xl:grid-cols-[5.5rem_minmax(0,1fr)_5.5rem_minmax(0,1fr)]">
        {items.map(([k, v]) => (
          <Fragment key={k}>
            <span className="text-muted-foreground">{k}</span>
            <span className="min-w-0 break-words select-text">{v}</span>
          </Fragment>
        ))}
      </div>
      {r.err && <div className="max-h-24 min-w-0 overflow-y-auto font-mono break-words whitespace-pre-wrap text-destructive select-text">{r.err}</div>}
      {time.length > 0 && <TimeBar parts={time} />}
      <div className="flex flex-wrap gap-1">
        {r.route_id ? (
          <Button variant="ghost" size="sm" asChild>
            <Link to={routeHref(r.route_id, r.t)}><Route />查看路由与原文</Link>
          </Button>
        ) : null}
        {r.session && <Button variant="ghost" size="sm" onClick={() => onFilter("q", r.session!)}>只看这个会话</Button>}
        {r.model && <Button variant="ghost" size="sm" onClick={() => onFilter("model", r.model)}>只看这个模型</Button>}
      </div>
    </div>
  );
}

// RequestsTable is the page of requests the ledger answered, newest
// first, as the server pages them; a row opens its details under it, the
// one open kept by the page.
export function RequestsTable({ rows, providers, open, onOpen, onFilter }: { rows: RequestRow[]; providers: Named[]; open: string | null; onOpen: (id: string | null) => void; onFilter: (k: "q" | "model", v: string) => void }) {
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
      <div className="min-h-0 flex-1 divide-y divide-hairline overflow-y-auto">
        {rows.map((r, i) => {
          const id = keys[i];
          const icon = iconOf.get(r.provider);
          const served = r.served && r.served !== asked(r) && r.served !== asked(r).split("/").pop() ? r.served : "";
          const hit = hitOf(r);
          return (
            <div key={id}>
              <button type="button" aria-expanded={open === id} onClick={() => onOpen(open === id ? null : id)} className={cn(grid, "min-h-9 w-full cursor-pointer items-center gap-x-2.5 px-3 text-left outline-none hover:bg-surface-2 focus-visible:bg-surface-2 pointer-coarse:min-h-11", open === id && "bg-surface-2")}>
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
                <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.cache)}>{hit === null || !r.in ? "—" : formatPct(hit)}</span>
                <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.ttft)}>{r.ttft_ms ? formatMs(r.ttft_ms) : "—"}</span>
                <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.ms)}>{formatMs(r.ms)}</span>
                <span className={cn("justify-end text-xs text-muted-foreground tabular-nums", cell.cost)}>{r.priced ? money(r.cost, r.provider) : "—"}</span>
                <span className={cn("truncate text-right text-xs tabular-nums", failed(r) ? "text-destructive" : "text-muted-foreground")} title={[r.status ? `HTTP ${r.status}` : "", r.err].filter(Boolean).join(" · ") || undefined}>{resultOf(r)}</span>
              </button>
              {open === id && <Details r={r} icon={icon} onFilter={onFilter} />}
            </div>
          );
        })}
      </div>
    </div>
  );
}
