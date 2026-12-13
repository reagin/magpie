import { useState } from "react";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { BarChart3 } from "lucide-react";
import { toast } from "sonner";
import { clearUsage, getUsage, type UsageState } from "@/api/usage.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { List } from "@/components/list";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { periodItems, usePeriod } from "@/hooks/use-period";
import { StaleMark } from "@/components/stale-mark";
import { useMoney } from "@/hooks/use-money";
import { formatInt, formatTokens } from "@/utils/format";
import { Breakdown } from "./breakdown";
import { UsageChart } from "./usage-chart";

function Readout({ value, label, sub }: { value: string; label: string; sub?: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5 px-4 py-3.5">
      <span className="text-xl font-semibold tabular-nums">{value}</span>
      <span className="text-2xs font-semibold tracking-[.05em] text-muted-foreground">{label}</span>
      <span className="truncate text-sub text-text-faint" title={sub}>{sub || " "}</span>
    </div>
  );
}

const nothing: Record<string, string> = { today: "今天没有调用", "7d": "这 7 天没有调用", "30d": "这 30 天没有调用", all: "还没有调用" };

// the period's totals: tokens, cache, reasoning and calls, then each
// hour's or day's tokens
function Summary({ u }: { u: UsageState }) {
  const calls = [u.errors && `${formatInt(u.errors)} 次失败`, u.canceled && `${formatInt(u.canceled)} 次已取消`, u.unpriced && `${formatInt(u.unpriced)} 次调用未计价`].filter(Boolean).join(" · ");
  return (
    <List>
      <div className="@container">
        <div className="grid grid-cols-2 gap-px bg-hairline *:bg-card @2xl:grid-cols-4">
          <Readout value={formatTokens(u.input + u.output)} label="TOKEN" sub={`输入 ${formatTokens(u.input)} · 输出 ${formatTokens(u.output)}`} />
          <Readout value={formatTokens(u.cache_read)} label="缓存读取" sub={u.cache_write ? `写入 ${formatTokens(u.cache_write)}` : ""} />
          <Readout value={formatTokens(u.reasoning)} label="推理" sub="计入输出" />
          <Readout value={formatInt(u.calls)} label="次调用" sub={calls} />
        </div>
      </div>
      <div className="px-4 pt-4 pb-3"><UsageChart series={u.series} /></div>
    </List>
  );
}

// UsagePage is the period's gateway calls: what they took, hour by hour
// or day by day, and by agent, provider, gateway key and model.
export function UsagePage() {
  const [period, setPeriod] = usePeriod();
  const [clearing, setClearing] = useState(false);
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["usage", "summary", period],
    queryFn: ({ signal }) => getUsage(period, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
  });
  const u = q.data;
  const money = useMoney();
  const clear = async () => {
    setClearing(false);
    try {
      await clearUsage();
      await qc.invalidateQueries({ queryKey: ["usage"] });
      toast.success("已清除全部用量");
    } catch (e) {
      toast.error("清除用量失败", { description: (e as Error).message });
    }
  };
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4 *:shrink-0">
      <div className="flex min-h-8 flex-wrap items-center gap-2">
        <Segmented label="时间范围" value={period} onChange={setPeriod} items={periodItems} />
        <span className="flex-1" />
        <StaleMark read={q} />
        {u && u.calls > 0 && (
          <span className="flex items-baseline gap-1.5" title={u.unpriced ? `${formatInt(u.unpriced)} 次调用没有价格，未计入费用` : undefined}>
            <span className="text-base font-semibold tabular-nums">{money(u.cost)}</span>
            <span className="text-sub text-muted-foreground">费用{u.unpriced ? ` · ${formatInt(u.unpriced)} 次未计价` : ""}</span>
          </span>
        )}
      </div>
      {q.isPending ? (
        <RegionLoading />
      ) : q.isError && !u ? (
        <RegionError title="读取用量失败" error={q.error} />
      ) : !u?.calls ? (
        <List><RegionEmpty icon={BarChart3} title={nothing[period]} className="py-10" /></List>
      ) : (
        <>
          <Summary u={u} />
          <Breakdown u={u} period={period} />
          <div className="flex flex-wrap items-center gap-2 px-0.5 text-sub text-text-faint">
            <span className="flex-1">根据供应商在每次网关调用中返回的用量统计</span>
            <Button variant="destructive" onClick={() => setClearing(true)}>清除全部用量…</Button>
          </div>
        </>
      )}
      <ConfirmDialog
        open={clearing}
        onOpenChange={setClearing}
        title="清除全部用量？"
        description="网关记下的每一次调用及其 token 和费用都会删除，删除后不能恢复。"
        action="清除"
        onConfirm={() => void clear()}
      />
    </div>
  );
}
