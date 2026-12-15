import { useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { RotateCw } from "lucide-react";
import { toast } from "sonner";
import { refreshAllowance, type Allowance, type QuotaWindow, type Slice } from "@/api/usage.api";
import { SectionLabel } from "@/components/list";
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
  const m = Math.round(ms / 60_000);
  if (m < 60) return `${Math.max(1, m)} 分钟后重置`;
  if (h < 24) return `${Math.round(h)} 小时后重置`;
  return `${at.format(new Date(w.resetsAt))} 重置`;
}

const units: Record<string, string> = { credits: "积分", requests: "请求", tokens: "token" };
const count = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 2 });

// what of a window is lost before its reset, or with none at all, and
// when: warning-coloured once that is within a week. Further off it is a
// line every credits window carries, not a warning.
function lapseOf(w: QuotaWindow): { text: string; soon: boolean } | null {
  const end = w.runsOutAt ? new Date(w.runsOutAt).getTime() : NaN;
  if (!(end > Date.now()) || !(w.runsOut && w.runsOut > 0)) return null;
  const n = count.format(w.runsOut) + (w.unit ? ` ${units[w.unit] ?? w.unit}` : "");
  return { text: `${n} 过期于 ${at.format(new Date(end))}`, soon: end - Date.now() < 7 * 86_400_000 };
}

// the meter's colour by how much is used: the data scale runs from the
// first chart colour to the warning and danger colours near the end; the
// share written beside it turns with it
const meter = (used: number) => (used >= 90 ? "bg-destructive" : used >= 70 ? "bg-warning" : "bg-chart-1");
const said = (used: number) => (used >= 90 ? "text-destructive" : used >= 70 ? "text-warning" : "text-text-secondary");

// how far through its time a window is, 0 to 1, where its start and reset
// are both known
function elapsedOf(w: QuotaWindow): number | null {
  if (!w.startsAt || !w.resetsAt || w.unlimited || w.notReadSince) return null;
  const a = new Date(w.startsAt).getTime();
  const b = new Date(w.resetsAt).getTime();
  if (!(b > a)) return null;
  return Math.max(0, Math.min(1, (Date.now() - a) / (b - a)));
}

// one window: its name and the share used over a thin bar, a tick on the
// bar where its time has got to, so use ahead of the time reads at a
// glance, and under it when it starts over
function Window({ w }: { w: QuotaWindow }) {
  if (w.text) {
    return (
      <div className="col-span-full flex min-w-0 items-baseline justify-between gap-2 text-2xs">
        <span className="min-w-0 truncate text-muted-foreground">{w.name}</span>
        <span className="min-w-0 truncate text-text-secondary">{w.display}</span>
      </div>
    );
  }
  const used = Math.max(0, Math.min(100, w.used));
  const unknown = !!w.notReadSince;
  const elapsed = elapsedOf(w);
  const sub = [w.display, resetOf(w)].filter(Boolean).join(" · ");
  const lapse = lapseOf(w);
  return (
    <div className="flex min-w-0 flex-col">
      <div className="mb-[3px] flex items-baseline justify-between gap-1.5 text-2xs">
        <span className="min-w-0 truncate text-muted-foreground">{w.name}</span>
        <span className={cn("shrink-0 font-semibold tabular-nums", w.unlimited || unknown ? "text-text-secondary" : said(used))}>{w.unlimited ? "不限" : unknown ? "—" : `已用 ${formatPct(used / 100)}`}</span>
      </div>
      <span className="relative h-1 rounded-full bg-foreground/[.07]" title={elapsed === null ? undefined : `时间已过 ${formatPct(elapsed)}`}>
        {!w.unlimited && !unknown && <i className={cn("absolute inset-y-0 left-0 rounded-full", meter(used))} style={{ width: `${used}%` }} />}
        {elapsed !== null && <span aria-hidden className="absolute -top-0.5 h-2 w-px -translate-x-1/2 bg-muted-foreground" style={{ left: `${elapsed * 100}%` }} />}
      </span>
      {sub && <span className="mt-1 truncate text-2xs text-text-faint">{sub}</span>}
      {lapse && <span className={cn("truncate text-2xs", sub ? "mt-px" : "mt-1", lapse.soon ? "text-warning" : "text-text-faint")} title={lapse.text}>{lapse.text}</span>}
    </div>
  );
}

// a card's figure on a line of its own: its name at the start, the amount
// at the end, as the card's largest number
function Figure({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex min-w-0 items-baseline justify-between gap-2">
      <span className="shrink-0 text-2xs text-muted-foreground">{label}</span>
      <span className="min-w-0 truncate text-lg leading-6 font-semibold tabular-nums" title={value}>{value}</span>
    </div>
  );
}

// one card of the grid: its icon and name, then a line of the account (or
// what was spent) and the plan at its end
function Card({ icon, name, who, plan, action, children }: { icon: string; name: string; who?: string; plan?: string; action?: ReactNode; children?: ReactNode }) {
  return (
    <div className="@container flex min-w-0 flex-col gap-2 rounded-card border bg-card px-3 pt-2.5 pb-3">
      <div>
        <div className="flex h-5 min-w-0 items-center gap-[7px]">
          <ProviderIcon name={icon} className="size-[17px]" />
          <span className="min-w-0 flex-1 truncate text-ctl font-semibold">{name}</span>
          {action}
        </div>
        {(who || plan) && (
          <div className="mt-1.5 flex min-w-0 items-baseline gap-2 text-2xs">
            <span className="min-w-0 flex-1 truncate text-text-secondary" title={who}>{who}</span>
            {plan && <span className="shrink-0 text-muted-foreground">{plan}</span>}
          </div>
        )}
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
          size="icon-sm"
          aria-label={`重新读取 ${a.name} 的额度`}
          className="-my-0.5 -mr-1.5 shrink-0 text-text-faint hover:text-foreground"
          onClick={() => void read()}
        >
          <RotateCw className={cn("size-3.5", busy && "animate-spin motion-reduce:animate-none")} />
        </Button>
      </TooltipTrigger>
      <TooltipContent>重新读取</TooltipContent>
    </Tooltip>
  );
}

const day = new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric" });

function Account({ a }: { a: Allowance }) {
  const plan = [a.plan, a.until && `有效期至${day.format(new Date(a.until))}`].filter(Boolean).join(" · ");
  return (
    <Card icon={a.icon} name={a.name} who={a.user} plan={plan} action={<Refresh a={a} />}>
      {a.windows.length > 0 && <div className="grid grid-cols-1 gap-x-3.5 gap-y-2 @[17rem]:grid-cols-2">{a.windows.map((w) => <Window key={w.name} w={w} />)}</div>}
      {a.balance && <Figure label="余额" value={a.balance} />}
      {a.error ? (
        <p className="truncate text-xs text-muted-foreground" title={a.error}>暂时无法获取额度：{a.error}</p>
      ) : a.readError ? (
        <p className="truncate text-2xs text-text-faint" title={a.readError}>没有读到最新的额度，显示的是{a.asOf ? ` ${at.format(new Date(a.asOf))} ` : "上次"}读到的</p>
      ) : null}
    </Card>
  );
}

// a provider that tells no balance or allowance: what the period's calls
// to it cost (their count while none is priced), and their tokens
function Spent({ s }: { s: Slice }) {
  const money = useMoney();
  const priced = s.cost > 0 || !s.unpriced;
  const tokens = s.input + s.output;
  return (
    <Card icon={s.icon ?? s.id} name={s.name ?? s.id} who={[`${formatInt(s.calls)} 次调用`, tokens > 0 && `${formatTokens(tokens)} token`].filter(Boolean).join(" · ")}>
      <Figure label={priced ? "费用" : "调用"} value={priced ? money(s.cost, s.id) : `${formatInt(s.calls)} 次`} />
    </Card>
  );
}

// Allowances is what each provider has, a card each under the section's
// name: an account's or key's windows as meters with when they reset, or
// its balance; a provider that tells neither, what the period's calls to
// it (providers) cost. As many cards a row as fit at 18rem, the row's
// last stretching across. None while there is nothing of either.
export function Allowances({ providers = [] }: { providers?: Slice[] }) {
  const q = useAllowances(true);
  const list = q.data ?? [];
  const has = new Set(list.map((a) => a.provider));
  const spent = providers.filter((s) => s.calls > 0 && !has.has(s.id));
  if (!list.length && !spent.length) return null;
  // named by what it holds: allowances, the calls of those that tell
  // none, or both
  const title = list.length && spent.length ? "额度与用量" : list.length ? "额度" : "供应商用量";
  return (
    <section className="flex flex-col gap-1">
      <SectionLabel>{title}</SectionLabel>
      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,18rem),1fr))] gap-2">
        {list.map((a) => <Account key={`${a.provider}|${a.user ?? ""}|${a.name}`} a={a} />)}
        {spent.map((s) => <Spent key={s.id} s={s} />)}
      </div>
    </section>
  );
}
