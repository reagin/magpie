import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { BarChart3, ListFilter } from "lucide-react";
import { toast } from "sonner";
import { clearUsage, getUsage, hitRate, speedOf, ttftOf, type Period, type Slice, type UsageState } from "@/api/usage.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { List } from "@/components/list";
import { PeriodPicker } from "@/components/period-picker";
import { Readout } from "@/components/readout";
import { callsHint, namedSessionsHint } from "@/constants/counts";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { StaleMark } from "@/components/stale-mark";
import { Button } from "@/components/ui/button";
import { periodHolding, usePeriod } from "@/hooks/use-period";
import { useMoney } from "@/hooks/use-money";
import { formatBytes, formatInt, formatMs, formatPct, formatTokens } from "@/utils/format";
import { requestsHref } from "@/utils/links";
import { Allowances } from "./allowances";
import { Breakdown } from "./breakdown";
import { ModelPriceDialog } from "./model-price-dialog";
import { UsageChart } from "./usage-chart";
import { UsageHeatmap } from "./usage-heatmap";

const nothing: Partial<Record<Period, string>> = { today: "今天没有调用", "last:24h": "这 24 小时没有调用", "7d": "这 7 天没有调用", "30d": "这 30 天没有调用", all: "还没有调用" };

const join = (parts: (string | false | undefined | 0)[]) => parts.filter(Boolean).join(" · ");

// the period's figures: what was used and spent, how the calls went, how
// much of the prompts the cache served, how fast the answers came, the
// bytes sent and the sessions
function Summary({ u, period }: { u: UsageState; period: Period }) {
  const money = useMoney();
  const hit = hitRate(u);
  const speed = speedOf(u);
  const ttft = ttftOf(u);
  const failRate = u.calls ? u.errors / u.calls : 0;
  const shares = u.up_bytes ? join([u.up_system && `系统提示词 ${formatPct(u.up_system / u.up_bytes)}`, u.up_tools && `工具定义 ${formatPct(u.up_tools / u.up_bytes)}`]) : "";
  return (
    <div className="@container overflow-hidden rounded-card border bg-card">
      <div className="grid grid-cols-2 gap-px bg-hairline *:bg-card @xl:grid-cols-4 @7xl:grid-cols-8">
        <Readout value={formatTokens(u.input + u.output)} label="TOKEN" sub={join([`输入 ${formatTokens(u.input)}`, `输出 ${formatTokens(u.output)}`, u.reasoning && `推理 ${formatTokens(u.reasoning)}`])} />
        <Readout value={u.cost || !u.unpriced ? money(u.cost) : null} empty="未计价" label="费用" sub={u.unpriced ? `${formatInt(u.unpriced)} 次${u.cost ? "未计价" : "调用的模型没有价格"}` : "全部已计价"} />
        <Readout
          value={formatInt(u.calls)}
          label="调用"
          hint={callsHint}
          tone={failRate >= 0.2 ? "bad" : failRate >= 0.05 ? "warn" : undefined}
          sub={u.errors ? <Link to={requestsHref({ period, status: "failed" })} className="underline-offset-2 hover:text-foreground hover:underline">{join([`失败 ${formatInt(u.errors)}`, u.canceled && `已取消 ${formatInt(u.canceled)}`])}</Link> : join(["没有失败", u.canceled && `已取消 ${formatInt(u.canceled)}`])}
        />
        <Readout value={hit === null ? null : formatPct(hit)} label="缓存命中率" meter={hit} sub={join([`读取 ${formatTokens(u.cache_read)}`, u.cache_write && `写入 ${formatTokens(u.cache_write)}`])} />
        <Readout value={speed === null ? null : `${Math.round(speed)} tok/s`} label="输出速度" sub={u.decode_n ? `${formatInt(u.decode_n)} 个流式回复` : "没有可计时的流式回复"} />
        <Readout value={ttft === null ? null : formatMs(ttft)} label="首字耗时" sub={u.timed ? `平均 · ${formatInt(u.timed)} 个回复` : "没有流式回复"} />
        <Readout value={formatBytes(u.up_bytes)} label="上行" sub={shares || `下行 ${formatBytes(u.down_bytes)}`} />
        <Readout value={formatInt(u.sessionCount)} label="会话" hint={namedSessionsHint} sub={`${formatInt(u.agents.length)} 个 Agent · ${formatInt(u.models.length)} 个模型`} />
      </div>
    </div>
  );
}

// UsagePage is what each account has left, the period's figures, the
// year's days, then the period's trend by kind and the calls by agent,
// provider, key, account or session beside them by model, where a
// model's price is set and its calls forgotten.
export function UsagePage() {
  const [period, setPeriod] = usePeriod();
  const navigate = useNavigate();
  const openDay = (day: string) => navigate(requestsHref({ day, period: periodHolding(period, day) }));
  const [clearing, setClearing] = useState<Slice | "all" | null>(null);
  const [pricing, setPricing] = useState<string | null>(null);
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["usage", "summary", period],
    queryFn: ({ signal }) => getUsage(period, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
  });
  const u = q.data;
  const clear = async () => {
    const what = clearing;
    setClearing(null);
    if (!what) return;
    try {
      await clearUsage(what === "all" ? undefined : { provider: what.provider ?? "", model: what.model ?? what.id });
      await qc.invalidateQueries({ queryKey: ["usage"] });
      toast.success(what === "all" ? "已清除全部用量" : `已清除 ${what.name} 的用量`);
    } catch (e) {
      toast.error("清除用量失败", { description: (e as Error).message });
    }
  };
  const one = clearing && clearing !== "all" ? clearing : null;
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 pb-4 *:shrink-0">
      <div className="flex min-h-8 flex-wrap items-center gap-2">
        <PeriodPicker value={period} onChange={setPeriod} />
        <span className="flex-1" />
        <StaleMark read={q} />
        <Button variant="ghost" size="action" asChild>
          <Link to={requestsHref({ period })}><ListFilter />查看请求</Link>
        </Button>
      </div>
      {q.isPending ? (
        <RegionLoading />
      ) : q.isError && !u ? (
        <RegionError title="读取用量失败" error={q.error} />
      ) : !u?.calls ? (
        <>
          <Allowances />
          <List><RegionEmpty icon={BarChart3} title={nothing[period] ?? "这段时间没有调用"} className="py-10" /></List>
          <UsageHeatmap onDay={openDay} />
        </>
      ) : (
        <>
          {/* what each account has left first, then the period's figures,
              the year's days, and the period's trend and rankings */}
          <Allowances providers={u.providers} />
          <Summary u={u} period={period} />
          <UsageHeatmap onDay={openDay} />
          <UsageChart u={u} />
          <Breakdown u={u} period={period} onPrice={(s) => setPricing(s.model ?? s.id)} onClear={(s) => setClearing(s)} />
          <div className="flex flex-wrap items-center gap-2 px-0.5 text-sub text-text-faint">
            <span className="flex-1">根据供应商在每次网关调用中返回的用量统计</span>
            <Button variant="destructive" onClick={() => setClearing("all")}>清除全部用量…</Button>
          </div>
        </>
      )}
      <ConfirmDialog
        open={!!clearing}
        onOpenChange={(o) => !o && setClearing(null)}
        title={one ? `清除 ${one.name} 的用量？` : "清除全部用量？"}
        description={one ? `网关记下的 ${one.sub ?? one.provider} 上 ${one.name} 的每一次调用及其 token 和费用都会删除，删除后不能恢复。` : "网关记下的每一次调用及其 token 和费用都会删除，删除后不能恢复。"}
        action="清除"
        onConfirm={() => void clear()}
      />
      <ModelPriceDialog model={pricing} onOpenChange={(o) => !o && setPricing(null)} />
    </div>
  );
}
