import { useState } from "react";
import { Gauge } from "lucide-react";
import type { Ledger, ProviderSpeed } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { cn } from "cn";
import { formatInt, formatMs, formatPct } from "@/utils/format";

type By = "model" | "provider";
const byItems: { value: By; label: string }[] = [
  { value: "model", label: "按模型" },
  { value: "provider", label: "按供应商" },
];

// SpeedTable ranks the models of the requests the filter keeps by how fast
// their answers wrote (the median over the streamed ones long enough to
// tell) and how long their first token took; by provider, it adds the
// tries each provider was sent and how many failed or answered with
// another model. A row keeps that model's requests.
export function SpeedTable({ l, onPick }: { l: Ledger; onPick: (model: string, provider?: string) => void }) {
  const [by, setBy] = useState<By>("model");
  const rows: (ProviderSpeed | (Ledger["speeds"][number] & { provider?: undefined }))[] = by === "model" ? l.speeds : l.provider_speeds;
  const sorted = [...rows].sort((a, b) => (b.tps ?? -1) - (a.tps ?? -1) || (a.ttft_ms ?? Infinity) - (b.ttft_ms ?? Infinity) || b.requests - a.requests);
  const fastest = Math.max(0, ...sorted.map((r) => r.tps ?? 0));
  const cols = by === "model" ? "grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)_5.5rem_4.5rem]" : "grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)_5.5rem_4.5rem] @2xl:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)_5.5rem_4.5rem_4.5rem_4.5rem]";
  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 flex-wrap items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="text-sm font-semibold">模型速度</span>
        <span className="text-2xs text-text-faint">只计输出 {formatInt(l.speed_min)} token 以上的流式回复</span>
        <span className="flex-1" />
        <Segmented label="速度按什么分" size="sm" value={by} onChange={setBy} items={byItems} />
      </div>
      <div className={cn("grid h-8 items-center gap-3 border-b border-hairline px-3.5 text-2xs font-semibold tracking-[.05em] text-muted-foreground", cols)} aria-hidden>
        <span>{by === "model" ? "模型" : "模型 · 供应商"}</span>
        <span>速度（中位）</span>
        <span className="text-right">首字（中位）</span>
        <span className="text-right">计入</span>
        {by === "provider" && <span className="hidden text-right @2xl:block">失败</span>}
        {by === "provider" && <span className="hidden text-right @2xl:block">换了模型</span>}
      </div>
      {!sorted.length ? (
        <RegionEmpty icon={Gauge} title="这段时间没有可以计速的回复" />
      ) : (
        <div className="max-h-[264px] divide-y divide-hairline overflow-y-auto">
          {sorted.map((r) => {
            const p = r as ProviderSpeed;
            const key = `${r.model}|${r.asked ?? ""}|${r.provider ?? ""}`;
            return (
              <button key={key} type="button" onClick={() => onPick(r.model, r.provider)} title={`只看 ${r.name} 的请求`} className={cn("grid min-h-10 w-full cursor-pointer items-center gap-3 px-3.5 py-1.5 text-left text-xs outline-none hover:bg-foreground/[.035] focus-visible:bg-foreground/[.05]", cols)}>
                <span className="flex min-w-0 flex-col">
                  <span className="truncate font-medium" title={r.model}>{r.name}</span>
                  {by === "provider" && (
                    <span className="flex min-w-0 items-center gap-1 text-2xs text-muted-foreground">
                      <ProviderIcon name={r.icon} className="size-3" />
                      <span className="truncate">{p.provider_name}</span>
                    </span>
                  )}
                </span>
                <span className="flex min-w-0 items-center gap-2">
                  <span className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-foreground/[.06]">
                    {r.tps ? <i className="block h-full rounded-full bg-chart-1" style={{ width: `${(r.tps / fastest) * 100}%` }} /> : null}
                  </span>
                  <span className="w-16 shrink-0 text-right font-medium tabular-nums">{r.tps ? `${Math.round(r.tps)} tok/s` : "—"}</span>
                </span>
                <span className="text-right tabular-nums">{r.ttft_ms ? formatMs(r.ttft_ms) : "—"}</span>
                <span className="text-right text-muted-foreground tabular-nums" title={by === "provider" ? `${formatInt(p.tries)} 次尝试` : undefined}>{formatInt(r.requests)}</span>
                {by === "provider" && (
                  <span className={cn("hidden text-right tabular-nums @2xl:block", p.failed ? "text-destructive" : "text-muted-foreground")}>{p.tries ? formatPct((p.failed ?? 0) / p.tries) : "—"}</span>
                )}
                {by === "provider" && <span className="hidden text-right text-muted-foreground tabular-nums @2xl:block">{p.swapped ? formatInt(p.swapped) : "—"}</span>}
              </button>
            );
          })}
        </div>
      )}
    </section>
  );
}
