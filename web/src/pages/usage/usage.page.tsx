import { useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { ChartColumn, ChevronLeft, ChevronRight, Download } from "lucide-react";
import { getRequests, requestsCSV, type Ledger, type Period } from "@/api/usage.api";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { formatInt, formatMoney, formatTokens } from "@/utils/format";
import { RequestsTable } from "./requests-table";
import { UsageChart } from "./usage-chart";

const pageSize = 100;
const allProviders = "__all";

function Readout({ label, value, tone }: { label: string; value: string; tone?: "danger" }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <span className={`text-xl font-semibold tabular-nums ${tone === "danger" ? "text-destructive" : ""}`}>{value}</span>
      <span className="text-xs text-muted-foreground">{label}</span>
    </div>
  );
}

function Summary({ l }: { l: Ledger }) {
  return (
    <div className="flex shrink-0 flex-col gap-4 rounded-lg border bg-card p-4">
      <div className="grid grid-cols-3 gap-4 sm:grid-cols-6">
        <Readout label="请求" value={formatInt(l.calls)} />
        <Readout label="失败" value={formatInt(l.errors)} tone={l.errors ? "danger" : undefined} />
        <Readout label="输入令牌" value={formatTokens(l.input)} />
        <Readout label="输出令牌" value={formatTokens(l.output)} />
        <Readout label="缓存读取" value={formatTokens(l.cache_read)} />
        <Readout label="费用" value={formatMoney(l.cost)} />
      </div>
      <UsageChart series={l.series} />
    </div>
  );
}

export function UsagePage() {
  const [period, setPeriod] = useState<Period>("7d");
  const [provider, setProvider] = useState(allProviders);
  const [offset, setOffset] = useState(0);
  const query = { period, provider: provider === allProviders ? undefined : provider, offset, limit: pageSize };
  const q = useQuery({
    queryKey: ["usage", "requests", query],
    queryFn: ({ signal }) => getRequests(query, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 10_000,
  });
  const l = q.data;
  const last = l ? Math.max(0, Math.ceil(l.total / pageSize) - 1) : 0;
  const page = Math.floor(offset / pageSize);

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-3 pb-4 sm:px-4">
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        <Segmented<Period>
          label="时间范围"
          value={period}
          onChange={(p) => { setPeriod(p); setOffset(0); }}
          items={[{ value: "today", label: "今天" }, { value: "7d", label: "7 天" }, { value: "30d", label: "30 天" }, { value: "all", label: "全部" }]}
        />
        <Select value={provider} onValueChange={(v) => { setProvider(v); setOffset(0); }}>
          <SelectTrigger className="w-44" aria-label="供应商"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value={allProviders}>全部供应商</SelectItem>
            {l?.providers.map((p) => <SelectItem key={p.id} value={p.id}>{p.name}</SelectItem>)}
          </SelectContent>
        </Select>
        <div className="flex-1" />
        <Button asChild variant="ghost">
          <a href={requestsCSV(query)} download><Download /><span className="max-sm:sr-only">导出 CSV</span></a>
        </Button>
      </div>
      {q.isPending ? (
        <RegionLoading />
      ) : q.isError ? (
        <RegionError title="读取用量失败" error={q.error} />
      ) : l ? (
        <>
          <Summary l={l} />
          <div className="flex h-[560px] shrink-0 flex-col overflow-hidden rounded-lg border bg-card">
            {l.rows.length === 0 ? (
              <RegionEmpty icon={ChartColumn} title="这段时间没有请求" />
            ) : (
              <RequestsTable rows={l.rows} />
            )}
            <div className="flex h-10 shrink-0 items-center justify-end gap-2 border-t px-3 text-xs text-muted-foreground tabular-nums">
              <span>{l.total ? `${formatInt(offset + 1)}–${formatInt(Math.min(offset + pageSize, l.total))} / ${formatInt(l.total)}` : "0"}</span>
              <Button variant="ghost" size="icon-sm" aria-label="上一页" onClick={() => setOffset(Math.max(0, offset - pageSize))}><ChevronLeft /></Button>
              <Button variant="ghost" size="icon-sm" aria-label="下一页" onClick={() => setOffset(Math.min(last, page + 1) * pageSize)}><ChevronRight /></Button>
            </div>
          </div>
        </>
      ) : null}
    </div>
  );
}
