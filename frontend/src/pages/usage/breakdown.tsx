import { useState } from "react";
import { Link } from "react-router";
import type { Period, Slice, UsageState } from "@/api/usage.api";
import { List, SectionLabel } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useMoney } from "@/hooks/use-money";
import { formatInt, formatTokens } from "@/utils/format";
import { requestsHref, type RequestsLink } from "@/utils/links";

type Metric = "tokens" | "calls" | "cost";
const metrics: { value: Metric; label: string }[] = [
  { value: "tokens", label: "Token" },
  { value: "calls", label: "调用" },
  { value: "cost", label: "费用" },
];
const amount = (s: Slice, m: Metric) => (m === "tokens" ? s.input + s.output : m === "calls" ? s.calls : s.cost);

type Dim = "agents" | "providers" | "callerKeys" | "accounts";

// the Requests page's filter a row of each dimension opens
const filterOf: Record<Dim | "models", (s: Slice) => RequestsLink> = {
  agents: (s) => ({ agent: s.id }),
  providers: (s) => ({ provider: s.id }),
  callerKeys: (s) => ({ callerKey: s.id }),
  accounts: (s) => ({ account: s.id }),
  // a model's slice is of one provider's, its id the two together; the
  // ledger matches the model by its own name
  models: (s) => ({ model: s.model ?? s.id, provider: s.provider }),
};
const dims: { value: Dim; label: string }[] = [
  { value: "agents", label: "Agent" },
  { value: "providers", label: "供应商" },
  { value: "callerKeys", label: "网关密钥" },
  { value: "accounts", label: "账号" },
];

// what a row says under its name: what it is of, its calls, and how soon
// its first tokens came
function subOf(s: Slice) {
  const ttft = s.timed && s.ttft_ms ? `首字 ${(s.ttft_ms / s.timed / 1000).toFixed(1)} 秒` : "";
  return [s.sub, `${formatInt(s.calls)} 次调用`, s.errors ? `${formatInt(s.errors)} 次失败` : "", ttft].filter(Boolean).join(" · ");
}

function Pick<T extends string>({ label, value, onChange, items }: { label: string; value: T; onChange: (v: T) => void; items: { value: T; label: string }[] }) {
  return (
    <Select value={value} onValueChange={(v) => onChange(v as T)}>
      <SelectTrigger size="sm" aria-label={label}><SelectValue /></SelectTrigger>
      <SelectContent align="end">
        {items.map((i) => <SelectItem key={i.value} value={i.value}>{i.label}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}

// the slices of one dimension, largest first by the metric picked, each
// with a bar against the largest; a row opens its calls on the Requests
// page
function Rows({ slices, metric, dim, period }: { slices: Slice[]; metric: Metric; dim: Dim | "models"; period: Period }) {
  const money = useMoney();
  const sorted = [...slices].sort((a, b) => amount(b, metric) - amount(a, metric));
  const max = Math.max(...sorted.map((s) => amount(s, metric)), 0);
  return (
    <List>
      <div className="max-h-[480px] overflow-y-auto">
        {sorted.map((s) => {
          const v = amount(s, metric);
          return (
            <Link key={s.id} to={requestsHref({ period, ...filterOf[dim](s) })} title={`查看 ${s.name} 的请求`} className="grid min-h-12 grid-cols-[minmax(0,1fr)_minmax(0,1fr)_10rem] items-center gap-4 border-b border-hairline px-3.5 py-2 outline-none select-none last:border-b-0 hover:bg-foreground/[.035] focus-visible:bg-foreground/[.05] max-sm:grid-cols-[minmax(0,1fr)_8.5rem]">
              <div className="flex min-w-0 items-center gap-3">
                <ProviderIcon name={s.icon} />
                <div className="min-w-0">
                  <div className="truncate text-sm font-medium" title={s.name}>{s.name}</div>
                  <div className="truncate text-sub text-muted-foreground" title={subOf(s)}>{subOf(s)}</div>
                </div>
              </div>
              <div className="h-1.5 overflow-hidden rounded-full bg-surface-2 max-sm:hidden" aria-hidden>
                <div className="h-full rounded-full bg-chart-1/70" style={{ width: `${max ? (v / max) * 100 : 0}%` }} />
              </div>
              <div className="min-w-0 text-right">
                <div className="text-sm font-semibold tabular-nums">{metric === "tokens" ? formatTokens(v) : metric === "calls" ? formatInt(v) : money(v, dim === "providers" ? s.id : s.provider)}</div>
                <div className="truncate text-sub text-text-faint tabular-nums">
                  {metric === "cost" ? (s.unpriced ? `${formatInt(s.unpriced)} 次未计价` : "") : `输入 ${formatTokens(s.input)} · 输出 ${formatTokens(s.output)}`}
                </div>
              </div>
            </Link>
          );
        })}
      </div>
    </List>
  );
}

// Breakdown is the period's calls by agent, provider, gateway key or
// account, then by model, each by tokens, calls or cost.
export function Breakdown({ u, period }: { u: UsageState; period: Period }) {
  const have = dims.filter((d) => (u[d.value] ?? []).length > 0);
  const [dim, setDim] = useState<Dim>("agents");
  const [byM, setByM] = useState<Metric>("tokens");
  const [modelM, setModelM] = useState<Metric>("tokens");
  const shown = have.some((d) => d.value === dim) ? dim : have[0]?.value;
  return (
    <>
      {shown && (
        <section className="flex flex-col gap-1.5">
          <SectionLabel aside={<Pick label="按什么排序" value={byM} onChange={setByM} items={metrics} />}>
            {have.length > 1 ? <Pick label="按什么分组" value={shown} onChange={setDim} items={have} /> : have[0].label}
          </SectionLabel>
          <Rows slices={u[shown]} metric={byM} dim={shown} period={period} />
        </section>
      )}
      {u.models.length > 0 && (
        <section className="flex flex-col gap-1.5">
          <SectionLabel aside={<Pick label="模型按什么排序" value={modelM} onChange={setModelM} items={metrics} />}>模型</SectionLabel>
          <Rows slices={u.models} metric={modelM} dim="models" period={period} />
        </section>
      )}
    </>
  );
}
