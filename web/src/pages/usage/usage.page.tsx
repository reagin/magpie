import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { getRequests, type Ledger } from "@/api/usage.api";
import { List } from "@/components/list";
import { RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { periodItems, usePeriod } from "@/hooks/use-period";
import { formatInt, formatMoney, formatTokens } from "@/utils/format";
import { UsageChart } from "./usage-chart";

function Readout({ label, value, tone }: { label: string; value: string; tone?: "danger" }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <span className={`text-xl font-semibold tabular-nums ${tone === "danger" ? "text-destructive" : ""}`}>{value}</span>
      <span className="text-sub text-muted-foreground">{label}</span>
    </div>
  );
}

const nothing: Record<string, string> = { today: "今天没有调用。", "7d": "这 7 天没有调用。", "30d": "这 30 天没有调用。", all: "还没有调用。" };

function Overview({ l, period }: { l: Ledger; period: string }) {
  if (!l.calls) {
    return (
      <List>
        <p className="px-4 py-5 text-center text-xs text-muted-foreground">{nothing[period]}这里统计经过 magpie 网关的调用。</p>
      </List>
    );
  }
  return (
    <List>
      <div className="grid grid-cols-2 gap-4 px-4 py-3.5 sm:grid-cols-5">
        <Readout label="请求" value={formatInt(l.calls)} />
        <Readout label="失败" value={formatInt(l.errors)} tone={l.errors ? "danger" : undefined} />
        <Readout label="输入令牌" value={formatTokens(l.input)} />
        <Readout label="输出令牌" value={formatTokens(l.output)} />
        <Readout label="缓存读取" value={formatTokens(l.cache_read)} />
      </div>
      <div className="px-4 py-3.5"><UsageChart series={l.series} /></div>
    </List>
  );
}

export function UsagePage() {
  const [period, setPeriod] = usePeriod();
  const q = useQuery({
    queryKey: ["usage", "requests", { period, limit: 1 }],
    queryFn: ({ signal }) => getRequests({ period, limit: 1 }, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
  });
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 pb-4">
      <div className="flex min-h-7 shrink-0 flex-wrap items-center gap-2">
        <Segmented label="时间范围" value={period} onChange={setPeriod} items={periodItems} />
        <span className="flex-1" />
        {q.data && (
          <span className="flex items-baseline gap-1.5">
            <span className="text-base font-semibold tabular-nums">{formatMoney(q.data.cost)}</span>
            <span className="text-sub text-muted-foreground">费用</span>
          </span>
        )}
      </div>
      {q.isPending ? <RegionLoading /> : q.isError ? <RegionError title="读取用量失败" error={q.error} /> : <Overview l={q.data} period={period} />}
    </div>
  );
}
