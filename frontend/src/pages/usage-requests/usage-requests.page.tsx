import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router";
import { ArrowLeftRight, ChevronLeft, ChevronRight, Download } from "lucide-react";
import { getRequests, requestsCSV, type Ledger } from "@/api/usage.api";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { periodItems, usePeriod } from "@/hooks/use-period";
import { formatInt, formatTokens } from "@/utils/format";
import { RequestsTable } from "./requests-table";

const pageSize = 100;
const allProviders = "__all";

type Status = "all" | "failed" | "retried";
const statusItems: { value: Status; label: string }[] = [
  { value: "all", label: "全部" },
  { value: "failed", label: "失败" },
  { value: "retried", label: "重试后成功" },
];

// the filter's totals in one line, leaving out what it lacks: its rows,
// and the tokens of the calls the gateway counts
function totalsOf(l: Ledger) {
  const ttft = l.timed && l.ttft_ms ? `首字平均 ${(l.ttft_ms / l.timed / 1000).toFixed(1)} 秒` : "";
  return [
    `${formatInt(l.total)} 个请求`,
    `输入 ${formatTokens(l.input)}`,
    `输出 ${formatTokens(l.output)}`,
    l.cache_read ? `缓存读取 ${formatTokens(l.cache_read)}` : "",
    l.canceled ? `${formatInt(l.canceled)} 次已取消` : "",
    ttft,
  ].filter(Boolean).join(" · ");
}

export function UsageRequestsPage() {
  const [period, setPeriod] = usePeriod();
  const [params, setParams] = useSearchParams();
  const provider = params.get("provider") ?? allProviders;
  const status = (statusItems.find((s) => s.value === params.get("status"))?.value ?? "all") as Status;
  const offset = Math.max(0, Number(params.get("offset")) || 0);
  const set = (k: string, v: string | null) => setParams((q) => { if (v === null) q.delete(k); else q.set(k, v); if (k !== "offset") q.delete("offset"); return q; }, { replace: true });
  const query = { period, provider: provider === allProviders ? undefined : provider, failed: status === "failed", retried: status === "retried", offset, limit: pageSize };
  const q = useQuery({
    queryKey: ["usage", "requests", query],
    queryFn: ({ signal }) => getRequests(query, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
  });
  const l = q.data;
  const last = l ? Math.max(0, Math.ceil(l.total / pageSize) - 1) : 0;
  const page = Math.floor(offset / pageSize);
  const totals = l?.total ? totalsOf(l) : "";

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 px-4 pb-4">
      <div className="flex min-h-8 shrink-0 flex-wrap items-center gap-2">
        <Segmented label="时间范围" value={period} onChange={setPeriod} items={periodItems} />
        <Select value={provider} onValueChange={(v) => set("provider", v === allProviders ? null : v)}>
          <SelectTrigger aria-label="供应商"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value={allProviders}>全部供应商</SelectItem>
            {l?.providers.map((p) => <SelectItem key={p.id} value={p.id}>{p.name}</SelectItem>)}
          </SelectContent>
        </Select>
        <Segmented label="状态" size="sm" value={status} onChange={(v) => set("status", v === "all" ? null : v)} items={statusItems} />
        <span className="flex-1" />
        <Button asChild variant="ghost">
          <a href={requestsCSV(query)} download><Download />导出 CSV</a>
        </Button>
      </div>
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-card border bg-card">
        {q.isPending ? (
          <RegionLoading />
        ) : q.isError ? (
          <RegionError title="读取请求失败" error={q.error} />
        ) : !l || l.rows.length === 0 ? (
          <RegionEmpty icon={ArrowLeftRight} title={status === "all" ? "这段时间没有请求" : "没有符合条件的请求"} />
        ) : (
          <RequestsTable rows={l.rows} providers={l.providers} />
        )}
        <div className="flex h-9 shrink-0 items-center gap-1 border-t border-hairline px-3 text-xs text-muted-foreground tabular-nums">
          <span className="mr-auto min-w-0 truncate text-text-faint" title={totals}>{totals}</span>
          <span className="mr-1 shrink-0">{l?.total ? `${formatInt(offset + 1)}–${formatInt(Math.min(offset + pageSize, l.total))} / ${formatInt(l.total)}` : "0"}</span>
          <Button variant="ghost" size="icon-sm" aria-label="上一页" onClick={() => set("offset", String(Math.max(0, offset - pageSize)))}><ChevronLeft /></Button>
          <Button variant="ghost" size="icon-sm" aria-label="下一页" onClick={() => set("offset", String(Math.min(last, page + 1) * pageSize))}><ChevronRight /></Button>
        </div>
      </div>
    </div>
  );
}
