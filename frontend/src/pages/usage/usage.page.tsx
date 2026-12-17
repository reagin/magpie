import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { ListFilter } from "lucide-react";
import { toast } from "sonner";
import { clearUsage, getRequests, getUsage, type Period, type Slice } from "@/api/usage.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Page, PageBar } from "@/components/page";
import { PeriodPicker } from "@/components/period-picker";
import { RegionError, RegionLoading } from "@/components/region-state";
import { StaleMark } from "@/components/stale-mark";
import { Button } from "@/components/ui/button";
import { periodHolding, usePeriod } from "@/hooks/use-period";
import { requestsHref } from "@/utils/links";
import { Allowances } from "./allowances";
import { Breakdown } from "./breakdown";
import { ModelPriceDialog } from "./model-price-dialog";
import { SpeedTable } from "./speed-table";
import { TrendChart } from "./trend-chart";
import { UsageHeatmap } from "./usage-heatmap";

const nothing: Partial<Record<Period, string>> = { today: "今天没有请求", "last:24h": "这 24 小时没有请求", "7d": "这 7 天没有请求", "30d": "这 30 天没有请求", all: "还没有请求" };

// UsagePage is what each account has left, the year's days, then the
// period's trend by kind or by a dimension, the calls by agent, provider,
// key, account or session beside them by model, where a model's price is
// set and its calls forgotten, and each model's speed. Every figure leads
// to the requests it counts; the period's totals are the Requests page's
// line, the period being shared.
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
  // the period's requests as the ledger sums them, for the trend by a
  // dimension and the speeds: their sums alone, no page of rows
  const sums = useQuery({
    queryKey: ["usage", "requests", period, {}, "sums"],
    queryFn: ({ signal }) => getRequests(period, {}, { offset: 0, limit: 1 }, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
  });
  const l = sums.data;
  const toRequests = (f: Parameters<typeof requestsHref>[0]) => navigate(requestsHref({ period, ...f }));
  const clear = async () => {
    const what = clearing;
    setClearing(null);
    if (!what) return;
    try {
      await clearUsage(what === "all" ? undefined : { provider: what.provider ?? "", model: what.model ?? what.id });
      // all of it is read again everywhere: the routing history, the
      // sessions, the keys' and providers' spending went with the calls
      await qc.invalidateQueries(what === "all" ? undefined : { queryKey: ["usage"] });
      toast.success(what === "all" ? "已清除全部用量" : `已清除 ${what.name} 的用量`);
    } catch (e) {
      toast.error("清除用量失败", { description: (e as Error).message });
    }
  };
  const one = clearing && clearing !== "all" ? clearing : null;
  return (
    <Page>
      <PageBar className="flex-wrap gap-2">
        <PeriodPicker value={period} onChange={setPeriod} />
        <span className="flex-1" />
        <StaleMark read={q} />
        <Button variant="ghost" size="action" asChild>
          <Link to={requestsHref({ period })}><ListFilter />查看请求</Link>
        </Button>
      </PageBar>
      {q.isPending || sums.isPending ? (
        <RegionLoading />
      ) : q.isError && !u ? (
        <RegionError title="读取用量失败" error={q.error} />
      ) : u ? (
        <>
          {/* what each account has left first, then the year's days, and
              the period's trend and rankings; a period without calls keeps
              them all, its trend and rankings each saying so in place */}
          <Allowances providers={u.providers} accounts={u.accounts} period={period} />
          <UsageHeatmap onDay={openDay} />
          {l && (
            <TrendChart
              l={l}
              empty={nothing[period] ?? "这段时间没有请求"}
              onDay={openDay}
              onPick={(dim, s) => {
                // a model at a provider is both
                if (dim !== "modelAt") return toRequests({ [dim]: s.id });
                const at = s.id.indexOf("/");
                toRequests(at > 0 ? { provider: s.id.slice(0, at), model: s.id.slice(at + 1) } : { model: s.id });
              }}
            />
          )}
          <Breakdown u={u} period={period} onPrice={(s) => setPricing(s.model ?? s.id)} onClear={(s) => setClearing(s)} />
          {l && <SpeedTable l={l} onPick={(model, provider) => toRequests({ model, provider })} />}
          <div className="flex flex-wrap items-center gap-2 px-0.5 text-sub text-text-faint">
            <span className="flex-1">根据供应商在每次网关调用中返回的用量统计</span>
            <Button variant="destructive" onClick={() => setClearing("all")}>清除全部用量…</Button>
          </div>
        </>
      ) : null}
      <ConfirmDialog
        open={!!clearing}
        onOpenChange={(o) => !o && setClearing(null)}
        title={one ? `清除 ${one.name} 的用量？` : "清除全部用量？"}
        description={one ? `${one.sub ?? one.provider} 上 ${one.name} 到现在的调用不再计入用量页与请求页，密钥限额照常计算。` : "magpie 记下的每个请求都会删除：用量与费用、路由历史、上下文、录下的对话和请求原文。网关密钥的限额与供应商预算从零重新计算。删除后不能恢复。"}
        action="清除"
        onConfirm={() => void clear()}
      />
      <ModelPriceDialog model={pricing} onOpenChange={(o) => !o && setPricing(null)} />
    </Page>
  );
}
