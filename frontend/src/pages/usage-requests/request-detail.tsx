import { Fragment, useEffect, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "react-router";
import { ArrowLeft, ChevronDown, ChevronUp, FileSearch, FileText, MoreHorizontal } from "lucide-react";
import { ApiError } from "@/api/client";
import { getHistory, getRoute } from "@/api/trace.api";
import type { RequestRow } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { hasText, RequestTextDialog, type TextOpen } from "@/components/request-text";
import { headOf, RouteContext, RouteDiagram, RouteSteps, RouteTimes, sessionOf, textOpenOf, timed } from "@/components/route";
import { PageBar } from "@/components/page";
import { StatusMark } from "@/components/status-mark";
import { TimeBar } from "@/components/time-bar";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatBytes, formatDateTime, formatMs, formatPct, formatTokens } from "@/utils/format";
import { dayOf, routeHref } from "@/utils/links";
import { purposeName } from "./purposes";
import { agentLine, asked, failed, hitOf, resultOf, servedOf, timeOf, whenOf } from "./usage-requests.utils";

// Part is a section of the details: its name, a word beside it, and what
// it holds under them
function Part({ label, aside, children }: { label: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex min-w-0 flex-col gap-2 py-3 first:pt-0 last:pb-0" aria-label={label}>
      <div className="flex min-w-0 items-baseline gap-2">
        <h2 className="shrink-0 text-xs font-semibold">{label}</h2>
        {aside && <span className="min-w-0 truncate text-2xs text-muted-foreground">{aside}</span>}
      </div>
      {children}
    </section>
  );
}

// a section's state in one line, where it has nothing else to show
const Said = ({ children }: { children: ReactNode }) => <p className="text-xs text-muted-foreground">{children}</p>;

// the request's record: who asked and how it went out, what it carried,
// cost and came to
function Facts({ r, icon, session }: { r: RequestRow; icon?: string; session: string }) {
  const money = useMoney();
  const hit = hitOf(r);
  const speed = r.ttft_ms && r.ms > r.ttft_ms && r.out ? (r.out * 1000) / (r.ms - r.ttft_ms) : null;
  const items: [string, ReactNode][] = [
    ["时间", formatDateTime(r.t)],
    ["Agent", agentLine(r)],
    ["来源", r.client_ip || "—"],
    ["用途", r.kind ? purposeName(`kind:${r.kind}`) : "对话"],
    ["请求模型", <span className="font-mono">{asked(r) || "—"}</span>],
    ["实际模型", <span className="font-mono">{[r.served || r.model || "—", r.wire && `发出为 ${r.wire}`, r.upstream && `由 ${r.upstream} 应答`].filter(Boolean).join(" · ")}</span>],
    ["供应商", <span className="flex min-w-0 items-center gap-1.5"><ProviderIcon name={icon} className="size-3.5" />{[r.providerName || r.provider, r.host].filter(Boolean).join(" · ") || "—"}</span>],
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
  if (session) items.push(["会话", <span className="font-mono">{session}</span>]);
  if (r.rid) items.push(["请求 ID", <span className="font-mono">{r.rid}</span>]);
  return (
    <div className="@container flex flex-col gap-2 text-xs">
      <div className="grid grid-cols-[5.5rem_minmax(0,1fr)] gap-x-3 gap-y-1.5 @4xl:grid-cols-[5.5rem_minmax(0,1fr)_5.5rem_minmax(0,1fr)]">
        {items.map(([k, v]) => (
          <Fragment key={k}>
            <span className="text-muted-foreground">{k}</span>
            <span className="min-w-0 break-words select-text">{v}</span>
          </Fragment>
        ))}
      </div>
      {r.err && <div className="max-h-24 min-w-0 overflow-y-auto font-mono break-words whitespace-pre-wrap text-destructive select-text">{r.err}</div>}
    </div>
  );
}

// the ways through the requests the list shows, from one to the next
export type Step = { prev?: () => void; next?: () => void };

// RequestDetail is one request's whole story, the one place it is told:
// its record from the ledger, then, from its route while the history
// keeps it, how it was routed and why, where its time went, and its
// context window among its session's; its prompt, reply and text as it
// went open from its bar. ↑ and ↓ go to the request above and below it in
// the list it was opened from; ‹ 请求 goes back to that list.
export function RequestDetail({ row, icon, reading, error, step, onClose, onFilter }: {
  row: RequestRow | null;
  icon?: string;
  reading: boolean;
  error: unknown;
  step: Step;
  onClose: () => void;
  onFilter: (k: "session" | "model", v: string) => void;
}) {
  const id = row?.route_id ?? null;
  const day = row ? dayOf(row.t) : undefined;
  const routeQ = useQuery({
    queryKey: ["gateway", "route", id, day],
    queryFn: ({ signal }) => getRoute(id!, day, signal),
    enabled: id !== null,
    retry: false,
    staleTime: Infinity,
  });
  const route = routeQ.data ?? null;
  // its session's other requests, from its day's history, for the chart
  // beside its window
  const chartOf = route?.prompt ? sessionOf(route) : "";
  const dayQ = useQuery({
    queryKey: ["gateway", "history", day ?? ""],
    queryFn: ({ signal }) => getHistory(day, signal),
    enabled: !!chartOf,
    staleTime: 60_000,
  });
  // its text, all of it in one window, opened at a part from its window
  const [text, setText] = useState<TextOpen | null>(null);
  const open = (at?: string) => route && setText(textOpenOf(route, at));
  const busy = !!text;
  // ↑ and ↓ step through the list while nothing is open over the details
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (busy || e.altKey || e.metaKey || e.ctrlKey || (e.target as HTMLElement).closest("input, textarea, [role=menu], [role=dialog]")) return;
      const go = e.key === "ArrowUp" ? step.prev : e.key === "ArrowDown" ? step.next : undefined;
      if (!go) return;
      e.preventDefault();
      go();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [busy, step.prev, step.next]);
  const head = route ? headOf(route) : null;
  const gone = routeQ.error instanceof ApiError && routeQ.error.status === 404;
  const ledgerTime = row ? timeOf(row) : [];
  // an action's label goes on a short bar, its name kept
  const act = (label: string) => ({ "aria-label": label, title: label });
  const served = row ? servedOf(row) : "";
  // the conversation it was of: the one it named, else the one the
  // gateway found it in (the Context page's sessions)
  const session = row?.session || (route ? sessionOf(route) : "");
  return (
    <>
      <PageBar className="@container/bar gap-2">
        <Button variant="ghost" size="icon-sm" onClick={onClose} {...act("回到请求列表")}>
          <ArrowLeft />
        </Button>
        <span aria-hidden className="h-4 w-px shrink-0 bg-border" />
        {row && (
          // a short bar gives up the time first, then the result's word
          // (its mark stays, the word on its hover)
          <p className="flex min-w-0 flex-1 items-center gap-2 overflow-hidden text-xs">
            <span className="shrink-0 text-muted-foreground tabular-nums @max-xl/bar:hidden">{whenOf(row.t)}</span>
            <span className="min-w-0 truncate font-mono" title={[asked(row), served].filter(Boolean).join(" → ")}>
              {asked(row) || "—"}
              {served && <span className="text-text-faint"> → {served}</span>}
            </span>
            <span className={cn("flex shrink-0 items-center gap-1.5", failed(row) ? "text-destructive" : "text-muted-foreground")} title={resultOf(row)}>
              <StatusMark status={row.canceled ? "off" : failed(row) ? "fail" : "ok"} />
              <span className="@max-md/bar:hidden">{resultOf(row)}</span>
            </span>
          </p>
        )}
        {!row && <span className="flex-1" />}
        {route && hasText(textOpenOf(route)) && (
          <Button variant="ghost" size="sm" onClick={() => open()} {...act("请求内容")}><FileText /><span className="@max-xl/bar:hidden">请求内容</span></Button>
        )}
        {/* stepping is the keyboard's ↑ and ↓ under a pointer: a phone's
            bar, too short for it beside the request, goes back to the list */}
        {(step.prev || step.next) && (
          <div className="flex shrink-0 items-center @max-md/bar:hidden">
            <Button variant="ghost" size="icon-sm" onClick={step.prev} aria-label="上一个请求" title="上一个请求（↑）"><ChevronUp /></Button>
            <Button variant="ghost" size="icon-sm" onClick={step.next} aria-label="下一个请求" title="下一个请求（↓）"><ChevronDown /></Button>
          </div>
        )}
        {row && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label="更多操作" title="更多操作"><MoreHorizontal /></Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              {session && <DropdownMenuItem onSelect={() => onFilter("session", session)}>只看这个会话</DropdownMenuItem>}
              {row.model && <DropdownMenuItem onSelect={() => onFilter("model", row.model)}>只看这个模型</DropdownMenuItem>}
              {id !== null && !gone && (
                <DropdownMenuItem asChild>
                  <Link to={routeHref(id, row.t)}>在路由页回看</Link>
                </DropdownMenuItem>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
      </PageBar>
      <div className="@container flex flex-col divide-y divide-hairline rounded-card border bg-card px-4 py-3">
        {!row ? (
          reading ? <RegionLoading className="h-60" /> : error ? <RegionError className="h-60" title="读取请求失败" error={error} /> : <RegionEmpty className="h-60" icon={FileSearch} title="找不到这个请求的记录" />
        ) : (
          <>
            <Part label="概要">
              <Facts r={row} icon={icon} session={session} />
            </Part>
            <Part label="路由" aside={head && `${head.name}${head.tail}`}>
              {id === null ? (
                <Said>这个请求不是经网关路由的，没有路由记录</Said>
              ) : routeQ.isPending ? (
                <RegionLoading className="h-24" />
              ) : gone ? (
                <Said>网关没有这个请求的路由记录</Said>
              ) : !route ? (
                <RegionError className="h-24" title="读取路由失败" error={routeQ.error} />
              ) : (
                <div className="flex flex-col gap-2.5">
                  <RouteDiagram route={route} mode={head?.mode ?? ""} />
                  <RouteSteps route={route} />
                </div>
              )}
            </Part>
            {route && timed(route) ? (
              <Part label="耗时">
                <RouteTimes route={route} />
              </Part>
            ) : ledgerTime.length > 0 ? (
              <Part label="耗时">
                <TimeBar parts={ledgerTime} className="max-w-none text-ctl" />
              </Part>
            ) : null}
            {route?.prompt && (
              <Part label="上下文窗口">
                <RouteContext route={route} routes={dayQ.data?.routes ?? []} onPart={open} />
              </Part>
            )}
          </>
        )}
      </div>
      <RequestTextDialog open={text} onOpenChange={(o) => !o && setText(null)} linked={false} />
    </>
  );
}
