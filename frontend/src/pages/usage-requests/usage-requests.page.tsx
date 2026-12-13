import { useCallback, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router";
import { ArrowLeftRight, ChevronLeft, ChevronRight, Download } from "lucide-react";
import { getRequests, requestsCSV, type Ledger, type LedgerFilter, type Period, type Share } from "@/api/usage.api";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { StaleMark } from "@/components/stale-mark";
import { Button } from "@/components/ui/button";
import { rangeOf, usePeriod } from "@/hooks/use-period";
import { PeriodPicker } from "@/components/period-picker";
import { formatInt, formatTokens } from "@/utils/format";
import { requestsParams } from "@/utils/links";
import { FilterBar, SearchField, type Filter, type FilterKey } from "./filter-bar";
import { LedgerSummary } from "./ledger-summary";
import { RequestsTable } from "./requests-table";
import { SpeedTable } from "./speed-table";
import { TrendChart, type Dim } from "./trend-chart";
import { UsageHeatmap } from "./usage-heatmap";

const pageSize = 100;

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

// whether a period holds a day; a day outside it is shown in the
// shortest preset that holds it
function holds(p: Period, day: string): boolean {
  const r = rangeOf(p);
  if (r) return day >= r[0] && day <= r[1];
  const [y, m, d] = day.split("-").map(Number);
  const now = new Date();
  const ago = Math.round((new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime() - new Date(y, m - 1, d).getTime()) / 86_400_000);
  return p === "all" || ago <= 0 || (p === "last:24h" && ago <= 1) || (p === "7d" && ago < 7) || (p === "30d" && ago < 30);
}
const presetFor = (day: string): Period => (["today", "7d", "30d"] as const).find((p) => holds(p, day)) ?? "all";

// UsageRequestsPage is every call of a period the ledger keeps: what they
// add up to, their trend by a dimension, the calls a page at a time
// newest first, each model's speed, and the year's days. What it keeps is
// all in the address (period, status and utils/links' parameters), so
// every other page links here for a closer look, and every figure here
// narrows it further; new calls come in every 5 seconds on the first page
// while no row is open.
export function UsageRequestsPage() {
  const [period, setPeriod] = usePeriod();
  const [params, setParams] = useSearchParams();
  const status = (statusItems.find((s) => s.value === params.get("status"))?.value ?? "all") as Status;
  const offset = Math.max(0, Number(params.get("offset")) || 0);
  const filter: Filter = {};
  for (const k of requestsParams) {
    const v = params.get(k);
    if (v) filter[k] = v;
  }
  const setMany = useCallback(
    (change: Partial<Record<FilterKey | "status" | "offset" | "period", string | null>>) =>
      setParams((q) => {
        for (const [k, v] of Object.entries(change)) {
          if (v === null || v === undefined) q.delete(k);
          else q.set(k, v);
        }
        if (!("offset" in change)) q.delete("offset");
        return q;
      }, { replace: true }),
    [setParams],
  );
  const set = useCallback((k: FilterKey | "status" | "offset", v: string | null) => setMany({ [k]: v }), [setMany]);
  // a day keeps its calls, in a period long enough to hold it
  const pickDay = (day: string) => {
    setMany({ day, period: holds(period, day) ? period : presetFor(day) });
  };
  // a series of the chart keeps its calls: a model at a provider is both
  const pickSeries = (dim: Dim, s: Share) => {
    if (dim === "modelAt") {
      const at = s.id.indexOf("/");
      setMany(at > 0 ? { provider: s.id.slice(0, at), model: s.id.slice(at + 1) } : { model: s.id });
    } else setMany({ [dim]: s.id });
  };
  const [open, setOpen] = useState<string | null>(null);
  const ledgerFilter: LedgerFilter = { ...filter, failed: status === "failed", retried: status === "retried" };
  const q = useQuery({
    queryKey: ["usage", "requests", period, ledgerFilter, offset],
    queryFn: ({ signal }) => getRequests(period, ledgerFilter, { offset, limit: pageSize }, signal),
    placeholderData: keepPreviousData,
    // a later page or an open row stays put: new calls would push it down
    refetchInterval: offset > 0 || open ? false : 5_000,
  });
  const l = q.data;
  const last = l ? Math.max(0, Math.ceil(l.total / pageSize) - 1) : 0;
  const page = Math.floor(offset / pageSize);
  const totals = l?.total ? totalsOf(l) : "";
  const filtered = status !== "all" || Object.keys(filter).length > 0;

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 pb-4 *:shrink-0">
      <div className="flex min-h-8 flex-wrap items-center gap-2">
        <PeriodPicker value={period} onChange={setPeriod} />
        <Segmented label="状态" size="sm" value={status} onChange={(v) => set("status", v === "all" ? null : v)} items={statusItems} />
        <FilterBar filter={filter} ledger={l} onChange={set} />
        <span className="flex-1" />
        <StaleMark read={q} />
        <SearchField value={filter.q ?? ""} onChange={(v) => set("q", v)} />
        <Button asChild variant="ghost">
          <a href={requestsCSV(period, ledgerFilter)} download><Download />导出 CSV</a>
        </Button>
      </div>
      {l && l.calls > 0 && (
        <>
          <LedgerSummary l={l} onStatus={(s) => set("status", s)} />
          <TrendChart l={l} onPick={pickSeries} onDay={pickDay} />
        </>
      )}
      <div className="flex h-[min(640px,calc(100dvh-7rem))] min-h-80 flex-col overflow-hidden rounded-card border bg-card">
        {q.isPending ? (
          <RegionLoading />
        ) : q.isError && !l ? (
          <RegionError title="读取请求失败" error={q.error} />
        ) : !l || l.rows.length === 0 ? (
          <RegionEmpty icon={ArrowLeftRight} title={filtered ? "没有符合条件的请求" : "这段时间没有请求"} />
        ) : (
          <RequestsTable rows={l.rows} providers={l.providers} open={open} onOpen={setOpen} onFilter={set} />
        )}
        <div className="flex h-9 shrink-0 items-center gap-1 border-t border-hairline px-3 text-xs text-muted-foreground tabular-nums">
          <span className="mr-auto min-w-0 truncate text-text-faint" title={totals}>{totals}</span>
          <span className="mr-1 shrink-0">{l?.total ? `${formatInt(offset + 1)}–${formatInt(Math.min(offset + pageSize, l.total))} / ${formatInt(l.total)}` : "0"}</span>
          <Button variant="ghost" size="icon-sm" aria-label="上一页" onClick={() => set("offset", String(Math.max(0, offset - pageSize)))}><ChevronLeft /></Button>
          <Button variant="ghost" size="icon-sm" aria-label="下一页" onClick={() => set("offset", String(Math.min(last, page + 1) * pageSize))}><ChevronRight /></Button>
        </div>
      </div>
      {l && l.calls > 0 && <SpeedTable l={l} onPick={(model, provider) => setMany({ model, provider: provider ?? filter.provider ?? null })} />}
      <UsageHeatmap filter={{ ...ledgerFilter, day: undefined }} onDay={pickDay} />
    </div>
  );
}
