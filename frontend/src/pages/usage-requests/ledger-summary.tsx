import type { ReactNode } from "react";
import { hitRate, speedOf, ttftOf, type Ledger } from "@/api/usage.api";
import { Readout } from "@/components/readout";
import { callsHint } from "@/constants/counts";
import { useMoney } from "@/hooks/use-money";
import { formatInt, formatMs, formatPct, formatTokens } from "@/utils/format";

// a count in a readout's line that keeps the requests it counts
function Pick({ n, label, onPick }: { n: number; label: string; onPick: () => void }) {
  return (
    <button type="button" onClick={onPick} className="cursor-pointer underline-offset-2 outline-none hover:text-foreground hover:underline focus-visible:underline">
      {label} {formatInt(n)}
    </button>
  );
}

const join = (parts: ReactNode[]) => parts.filter(Boolean).flatMap((p, i) => (i ? [" · ", p] : [p]));

// LedgerSummary is what the requests the filter keeps add up to: how many
// and how they went (the failed and retried counts keep those), their
// tokens, cost, how much of the prompt came from the cache, how fast the
// answers wrote and how long the first token took.
export function LedgerSummary({ l, onStatus }: { l: Ledger; onStatus: (s: "failed" | "retried") => void }) {
  const money = useMoney();
  const hit = hitRate(l);
  const speed = speedOf(l);
  const ttft = ttftOf(l);
  // the rows the gateway turned away itself are listed, never sent on, so
  // no call: what the list holds beyond the calls
  const turned = Math.max(0, l.total - l.calls);
  const outcomes = join([
    l.errors ? <Pick key="f" n={l.errors} label="失败" onPick={() => onStatus("failed")} /> : null,
    turned ? `网关拒绝 ${formatInt(turned)}` : null,
    l.retried ? <Pick key="r" n={l.retried} label="重试后成功" onPick={() => onStatus("retried")} /> : null,
    l.canceled ? `已取消 ${formatInt(l.canceled)}` : null,
  ]);
  const failRate = l.calls ? l.errors / l.calls : 0;
  return (
    <div className="@container overflow-hidden rounded-card border bg-card">
      <div className="grid grid-cols-2 gap-px bg-hairline *:bg-card @2xl:grid-cols-3 @5xl:grid-cols-6">
        <Readout value={formatInt(l.calls)} label="调用" hint={callsHint} tone={failRate >= 0.2 ? "bad" : failRate >= 0.05 ? "warn" : undefined} sub={outcomes.length ? outcomes : "没有失败"} />
        <Readout value={formatTokens(l.input + l.output)} label="TOKEN" sub={join([`输入 ${formatTokens(l.input)}`, `输出 ${formatTokens(l.output)}`, l.reasoning ? `推理 ${formatTokens(l.reasoning)}` : ""])} />
        <Readout value={l.cost || !l.unpriced ? money(l.cost, l.provider) : null} empty="未计价" label="费用" sub={l.unpriced ? `${formatInt(l.unpriced)} 次${l.cost ? "未计价" : "调用的模型没有价格"}` : "全部已计价"} />
        <Readout value={hit === null ? null : formatPct(hit)} label="缓存命中率" meter={hit} sub={join([`读取 ${formatTokens(l.cache_read)}`, l.cache_write ? `写入 ${formatTokens(l.cache_write)}` : ""])} />
        <Readout value={speed === null ? null : `${Math.round(speed)} tok/s`} label="输出速度" sub={l.decode_n ? `${formatInt(l.decode_n)} 个流式回复` : "没有可计时的流式回复"} />
        <Readout value={ttft === null ? null : formatMs(ttft)} label="首字耗时" sub={l.timed ? `平均 · ${formatInt(l.timed)} 个回复` : "没有流式回复"} />
      </div>
    </div>
  );
}
