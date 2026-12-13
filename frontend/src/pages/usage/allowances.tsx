import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { RotateCw } from "lucide-react";
import { toast } from "sonner";
import { refreshAllowance, type Allowance, type QuotaWindow, type Slice } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { allowancesKey, useAllowances } from "@/hooks/use-allowances";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatPct, formatTokens } from "@/utils/format";

const at = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

// when a window starts over, by how far off it is
function resetOf(w: QuotaWindow): string {
  if (w.notReadSince) return "已重置，尚未读取";
  if (!w.resetsAt) return "";
  const ms = new Date(w.resetsAt).getTime() - Date.now();
  if (ms <= 0) return "即将重置";
  const h = ms / 3_600_000;
  if (h < 1) return `${Math.max(1, Math.round(ms / 60_000))} 分钟后重置`;
  if (h < 24) return `${Math.round(h)} 小时后重置`;
  return `${at.format(new Date(w.resetsAt))} 重置`;
}

// the meter's colour by how much is used: the data scale runs from the
// first chart colour to the warning and danger colours near the end
const meter = (used: number) => (used >= 90 ? "bg-destructive" : used >= 70 ? "bg-warning" : "bg-chart-1");

// one window: its name, how much is left as a bar, and when it resets
function Window({ w }: { w: QuotaWindow }) {
  if (w.text) {
    return (
      <div className="grid grid-cols-[minmax(0,7rem)_minmax(0,1fr)] items-center gap-3 text-xs">
        <span className="truncate text-muted-foreground">{w.name}</span>
        <span className="truncate">{w.display}</span>
      </div>
    );
  }
  const used = Math.max(0, Math.min(100, w.used));
  const unknown = !!w.notReadSince;
  return (
    <div className="grid grid-cols-[minmax(0,7rem)_minmax(0,1fr)_3rem] items-center gap-x-3 gap-y-0.5 text-xs">
      <span className="truncate text-muted-foreground" title={w.name}>{w.name}</span>
      <span className="h-1.5 overflow-hidden rounded-full bg-foreground/[.07]" aria-hidden>
        {!w.unlimited && !unknown && <i className={cn("block h-full rounded-full", meter(used))} style={{ width: `${used}%` }} />}
      </span>
      <span className="text-right font-medium tabular-nums">{w.unlimited ? "不限" : unknown ? "—" : formatPct(used / 100)}</span>
      <span />
      <span className="col-span-2 truncate text-2xs text-text-faint">{[w.display, resetOf(w)].filter(Boolean).join(" · ")}</span>
    </div>
  );
}

// a card's figure, named: what is left of a balance, or what was spent
function Figure({ label, value }: { label: string; value: string }) {
  return (
    <span className="flex shrink-0 items-baseline gap-1.5">
      <span className="text-xs text-muted-foreground">{label}</span>
      <span className="text-sm font-semibold tabular-nums">{value}</span>
    </span>
  );
}

function Head({ icon, name, plan, sub, children }: { icon: string; name: string; plan?: string; sub?: string; children?: React.ReactNode }) {
  return (
    <div className="flex min-w-0 items-center gap-2.5">
      <ProviderIcon name={icon} />
      <div className="min-w-0 flex-1">
        <div className="truncate text-sm font-medium">{name}{plan && <span className="ml-1.5 text-xs font-normal text-muted-foreground">{plan}</span>}</div>
        {sub && <div className="truncate text-sub text-muted-foreground">{sub}</div>}
      </div>
      {children}
    </div>
  );
}

// Refresh reads one card again, at the end of its head in the faint
// colour, and spins till the read is back
function Refresh({ a }: { a: Allowance }) {
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const read = async () => {
    if (busy) return;
    setBusy(true);
    try {
      qc.setQueryData(allowancesKey, await refreshAllowance(a.provider, a.user));
    } catch (e) {
      toast.error(`重新读取 ${a.name} 的额度失败`, { description: (e as Error).message });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size="icon"
          aria-label={`重新读取 ${a.name} 的额度`}
          className="-my-1 -mr-1.5 shrink-0 text-text-faint hover:text-foreground"
          onClick={() => void read()}
        >
          <RotateCw className={cn("size-3.5", busy && "animate-spin motion-reduce:animate-none")} />
        </Button>
      </TooltipTrigger>
      <TooltipContent>重新读取</TooltipContent>
    </Tooltip>
  );
}

function Account({ a }: { a: Allowance }) {
  const err = a.error || a.readError;
  return (
    <div className="flex min-w-0 flex-col gap-2.5 p-3.5">
      <Head icon={a.icon} name={a.name} plan={a.plan} sub={a.user}>
        {a.balance && <Figure label="余额" value={a.balance} />}
        <Refresh a={a} />
      </Head>
      {a.windows.length > 0 && <div className="flex flex-col gap-2">{a.windows.map((w) => <Window key={w.name} w={w} />)}</div>}
      {err && <p className="truncate text-xs text-destructive" title={err}>{err}</p>}
    </div>
  );
}

// a provider that tells no balance or allowance: what the period's calls
// to it cost (their count while none is priced), and their tokens
function Spent({ s }: { s: Slice }) {
  const money = useMoney();
  const priced = s.cost > 0 || !s.unpriced;
  const tokens = s.input + s.output;
  return (
    <div className="flex min-w-0 flex-col gap-2.5 p-3.5">
      <Head icon={s.icon ?? s.id} name={s.name ?? s.id} sub={[priced && `${formatInt(s.calls)} 次调用`, tokens > 0 && `${formatTokens(tokens)} token`].filter(Boolean).join(" · ")}>
        <Figure label={priced ? "费用" : "调用"} value={priced ? money(s.cost, s.id) : `${formatInt(s.calls)} 次`} />
      </Head>
    </div>
  );
}

// Allowances is what each provider has: an account's or key's windows as
// meters with when they reset, or its balance; a provider that tells
// neither, what the period's calls to it (providers) cost. None while
// there is nothing of either.
export function Allowances({ providers = [] }: { providers?: Slice[] }) {
  const q = useAllowances(true);
  const list = q.data ?? [];
  const has = new Set(list.map((a) => a.provider));
  const spent = providers.filter((s) => s.calls > 0 && !has.has(s.id));
  if (!list.length && !spent.length) return null;
  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="text-sm font-semibold">供应商额度</span>
      </div>
      <div className="-mr-px -mb-px grid grid-cols-1 *:border-r *:border-b *:border-hairline @2xl:grid-cols-2 @5xl:grid-cols-3">
        {list.map((a) => <Account key={`${a.provider}|${a.user ?? ""}|${a.name}`} a={a} />)}
        {spent.map((s) => <Spent key={s.id} s={s} />)}
      </div>
    </section>
  );
}
