import { useState } from "react";
import { Link } from "react-router";
import { DollarSign, ListFilter, ListOrdered, MoreHorizontal, Trash2 } from "lucide-react";
import { hitRate, type Period, type Slice, type UsageState } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatPct, formatTokens } from "@/utils/format";
import { requestsHref, type RequestsLink } from "@/utils/links";

type Metric = "tokens" | "calls" | "cost";
const metrics: { value: Metric; label: string }[] = [
  { value: "tokens", label: "Token" },
  { value: "calls", label: "请求" },
  { value: "cost", label: "费用" },
];
// tokens in and out, the cache aside, as every page counts them
const amount = (s: Slice, m: Metric) => (m === "tokens" ? s.input + s.output : m === "calls" ? s.calls : s.cost);

type Dim = "agents" | "providers" | "providerKeys" | "callerKeys" | "accounts" | "sessions";
const dims: { value: Dim; label: string }[] = [
  { value: "agents", label: "Agent" },
  { value: "providers", label: "供应商" },
  { value: "providerKeys", label: "供应商密钥" },
  { value: "callerKeys", label: "网关密钥" },
  { value: "accounts", label: "账号" },
  { value: "sessions", label: "会话" },
];

// the Requests page's filter a row of each dimension opens: a provider
// key's and a session's calls are found by their id among a call's words
const filterOf: Record<Dim | "models", (s: Slice) => RequestsLink> = {
  agents: (s) => ({ agent: s.id }),
  providers: (s) => ({ provider: s.id }),
  providerKeys: (s) => ({ provider: s.provider, q: s.providerKeyId }),
  callerKeys: (s) => ({ callerKey: s.id }),
  accounts: (s) => ({ account: s.id }),
  sessions: (s) => ({ q: s.id }),
  // a model's slice is of one provider's, its id the two together; the
  // ledger matches the model by its own name
  models: (s) => ({ model: s.model ?? s.id, provider: s.provider }),
};

// the lists whose rows are each one provider's calls, which say their own
// cache hit rate; an agent's or a key's mix providers
const hitDims: (Dim | "models")[] = ["models", "accounts", "providers"];

// lowHit is a hit rate to mark: a cache read back for under half of its
// prompt, over five calls or more. A cache that works reads most of an
// agent's prompt back, so under half is one that isn't working and the
// prompt is billed in full; fewer calls are a conversation's first turns,
// which only write it. A decision model's short asks are meant to be
// cached little, so its rate is never marked.
const lowHit = (s: Slice, hit: number) => hit < 0.5 && s.calls >= 5 && !s.decides;

const when = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

// what a row is called and says under its name: what it is of, its
// calls, and how soon its first tokens came
function labelOf(s: Slice, dim: Dim | "models", u: UsageState): { name: string; sub: string; icon?: string; mono?: boolean } {
  const provider = u.providers.find((p) => p.id === s.provider);
  const ttft = s.timed && s.ttft_ms ? `首字 ${(s.ttft_ms / s.timed / 1000).toFixed(1)} 秒` : "";
  const calls = [`${formatInt(s.calls)} 个请求`, s.errors ? `${formatInt(s.errors)} 个失败` : "", ttft];
  if (dim === "providerKeys") return { name: s.providerKeyName || `${provider?.name ?? s.provider} · ${s.providerKeyId}`, sub: [provider?.name ?? s.provider, ...calls].filter(Boolean).join(" · "), icon: provider?.icon };
  if (dim === "sessions") {
    const agent = u.agents.find((a) => a.id === s.agent);
    return { name: s.id, sub: [agent?.name ?? s.agent, ...calls, s.last ? `最近 ${when.format(new Date(s.last))}` : ""].filter(Boolean).join(" · "), icon: agent?.icon, mono: true };
  }
  if (dim === "callerKeys" && s.id === "none" && s.name === "No gateway key") return { name: "无网关密钥", sub: calls.filter(Boolean).join(" · ") };
  return { name: s.name || s.id, sub: [s.sub, ...calls].filter(Boolean).join(" · "), icon: s.icon };
}

// a model row's menu: its requests, its price, and forgetting its calls
function ModelMenu({ s, href, onPrice, onClear }: { s: Slice; href: string; onPrice: () => void; onClear: () => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`${s.name} 更多操作`} className="relative z-10"><MoreHorizontal /></Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem asChild><Link to={href}><ListFilter />查看请求</Link></DropdownMenuItem>
        <DropdownMenuItem onSelect={onPrice}><DollarSign />设置价格…</DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" onSelect={onClear}><Trash2 />清除该模型用量…</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// one card of slices, largest first by the metric picked, each with its
// share as a bar; a row opens its calls on the Requests page
function Card({ title, slices, dim, u, period, aside, onPrice, onClear }: { title: React.ReactNode; slices: Slice[]; dim: Dim | "models"; u: UsageState; period: Period; aside?: string; onPrice?: (s: Slice) => void; onClear?: (s: Slice) => void }) {
  const money = useMoney();
  const [metric, setMetric] = useState<Metric>("tokens");
  const sorted = [...slices].sort((a, b) => amount(b, metric) - amount(a, metric));
  const total = sorted.reduce((a, s) => a + amount(s, metric), 0);
  const max = Math.max(...sorted.map((s) => amount(s, metric)), 0);
  const fmt = (s: Slice, v: number) => (metric === "tokens" ? formatTokens(v) : metric === "calls" ? formatInt(v) : money(v, dim === "providers" ? s.id : s.provider));
  return (
    <section className="flex min-w-0 flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="min-w-0 truncate text-sm font-semibold">{title}</span>
        {aside && <span className="truncate text-2xs text-text-faint">{aside}</span>}
        <span className="flex-1" />
        <Segmented label="按什么排序" size="sm" value={metric} onChange={setMetric} items={metrics} />
      </div>
      {!sorted.length ? (
        <RegionEmpty icon={ListOrdered} title="没有调用" />
      ) : (
        <div className="max-h-[432px] divide-y divide-hairline overflow-y-auto">
          {sorted.map((s) => {
            const v = amount(s, metric);
            const l = labelOf(s, dim, u);
            const href = requestsHref({ period, ...filterOf[dim](s) });
            const hit = hitDims.includes(dim) ? hitRate(s) : null;
            const hitWord = hit === null ? "" : `命中 ${formatPct(hit)}`;
            const line = metric === "cost" ? (s.unpriced ? `${formatInt(s.unpriced)} 次未计价` : "") : `输入 ${formatTokens(s.input)} · 输出 ${formatTokens(s.output)}`;
            return (
              <div key={s.id} className="relative grid min-h-12 grid-cols-[minmax(0,1fr)_minmax(0,9rem)_8.5rem] items-center gap-3 px-3.5 py-2 hover:bg-foreground/[.035] has-[a:focus-visible]:bg-foreground/[.05] max-sm:grid-cols-[minmax(0,1fr)_7rem] [&:has([data-menu])]:grid-cols-[minmax(0,1fr)_minmax(0,9rem)_8.5rem_24px] max-sm:[&:has([data-menu])]:grid-cols-[minmax(0,1fr)_7rem_24px]">
                <div className="flex min-w-0 items-center gap-3">
                  <ProviderIcon name={l.icon} />
                  <div className="min-w-0">
                    <Link to={href} className={cn("block truncate text-sm font-medium outline-none select-none after:absolute after:inset-0", l.mono && "font-mono text-xs")}>{l.name}</Link>
                    <div className="truncate text-sub text-muted-foreground">{l.sub}</div>
                  </div>
                </div>
                <div className="flex items-center gap-2 max-sm:hidden" aria-hidden>
                  <span className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-foreground/[.06]">
                    <i className="block h-full rounded-full bg-chart-1/75" style={{ width: `${max ? (v / max) * 100 : 0}%` }} />
                  </span>
                  <span className="w-9 text-right text-2xs text-text-faint tabular-nums">{total ? formatPct(v / total) : ""}</span>
                </div>
                <div className="min-w-0 text-right">
                  <div className="text-sm font-semibold tabular-nums">{fmt(s, v)}</div>
                  <div className="truncate text-sub text-text-faint tabular-nums" title={[hitWord, line].filter(Boolean).join(" · ") || undefined}>
                    {hit !== null && <span className={cn(lowHit(s, hit) && "text-destructive")}>{hitWord}</span>}
                    {hitWord && line && " · "}
                    {line}
                  </div>
                </div>
                {onPrice && onClear && (
                  <span data-menu>
                    <ModelMenu s={s} href={href} onPrice={() => onPrice(s)} onClear={() => onClear(s)} />
                  </span>
                )}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}

// Breakdown is the period's calls by agent, provider, provider key,
// gateway key, account or session beside its calls by model, each ranked
// by tokens, calls or cost; a model's menu sets its price or forgets its
// calls. Side by side the two are as tall as the taller. A period without
// calls keeps both cards, each saying so.
export function Breakdown({ u, period, onPrice, onClear }: { u: UsageState; period: Period; onPrice: (s: Slice) => void; onClear: (s: Slice) => void }) {
  const have = dims.filter((d) => (u[d.value] ?? []).length > 0);
  const [dim, setDim] = useState<Dim>("agents");
  const shown = have.some((d) => d.value === dim) ? dim : have[0]?.value;
  const title = !shown ? `按${dims[0].label}` : have.length > 1 ? (
    <Select value={shown} onValueChange={(v) => setDim(v as Dim)}>
      {/* a title that picks: written as the card beside it writes its own,
          with a chevron, rather than as a grey select */}
      <SelectTrigger aria-label="按什么分组" className="-ml-1.5 h-7 gap-0.5 bg-transparent px-1.5 text-sm font-semibold text-foreground hover:bg-pill">按<SelectValue /></SelectTrigger>
      <SelectContent>
        {have.map((d) => <SelectItem key={d.value} value={d.value}>{d.label}</SelectItem>)}
      </SelectContent>
    </Select>
  ) : (
    `按${have[0].label}`
  );
  const aside = shown === "sessions" && u.sessionCount > u.sessions.length ? `前 ${formatInt(u.sessions.length)} 个，共 ${formatInt(u.sessionCount)} 个` : undefined;
  return (
    <div className="@container">
      <div className="grid grid-cols-1 gap-3 @5xl:grid-cols-2">
        <Card title={title} slices={shown ? u[shown] : []} dim={shown ?? dims[0].value} u={u} period={period} aside={aside} />
        <Card title="按模型" slices={u.models} dim="models" u={u} period={period} onPrice={onPrice} onClear={onClear} />
      </div>
    </div>
  );
}
