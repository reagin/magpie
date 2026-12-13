import { Link } from "react-router";
import { ListFilter } from "lucide-react";
import type { Allowance, Slice } from "@/api/usage.api";
import type { Provider } from "@/api/providers.api";
import { Tag } from "@/components/list";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatPct, formatTokens } from "@/utils/format";
import { requestsHref } from "@/utils/links";

const billingNames: Record<string, string> = { plan: "套餐", payg: "按量", mixed: "混合计费" };
const periodNames: Record<string, string> = { day: "每天", week: "每周", month: "每月" };
const until = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });

// the keys and accounts of a provider resting now
export function restingOf(p: Provider): number {
  const now = Date.now();
  const keys = p.keyList.filter((k) => [k.rest, ...(k.rests ?? [])].some((r) => r && new Date(r.until).getTime() > now)).length;
  const accounts = Object.values(p.accountRests ?? {}).filter((rs) => rs.some((r) => new Date(r.until).getTime() > now)).length;
  return keys + accounts;
}

// what keeps a provider from serving, or will: none set up, a proxy gone,
// a budget spent, keys resting
export function issuesOf(p: Provider): string[] {
  if (p.off) return [];
  const out: string[] = [];
  if (!p.ready) out.push(p.account ? "未登录" : "缺少密钥");
  if (p.proxyGone) out.push(`代理 ${p.proxyGone} 不在这台电脑`);
  if (p.budgets?.some((b) => b.held)) out.push("预算已用完");
  const n = restingOf(p);
  if (n) out.push(`${n} 个${p.account ? "账号" : " Key "}休息中`);
  return out;
}

// the tags after a provider's name: how it bills, and its rate now when
// not the list price
export function ProviderTags({ p }: { p: Provider }) {
  const billing = p.billingKind ? billingNames[p.billingKind] : "";
  const rate = p.rateNow && Math.abs(p.rateNow - 1) > 0.001 ? `现价 ${Number(p.rateNow.toFixed(2))}×` : "";
  if (!billing && !rate) return null;
  return (
    <span className="flex shrink-0 items-center gap-1 max-sm:hidden">
      {billing && <Tag className="h-4">{billing}</Tag>}
      {rate && <Tag className="h-4">{rate}</Tag>}
    </span>
  );
}

// the row's second line: where its requests go, the models it gives the
// agents, and what it served today; on a wide row today's calls and
// tokens move to columns of their own at its end (ProviderFacts), so the
// line keeps only its failures
export function SubLine({ p, today }: { p: Provider; today?: Slice }) {
  const user = p.account?.logins?.find((l) => l.active)?.user;
  const where = user ?? p.host;
  if (p.off) return <>{where} · 已关闭</>;
  if (!p.ready) return <>{where} · {p.account ? "未登录" : "缺少密钥"}</>;
  // one that only draws offers its image models, apart from the chat ones
  const draws = p.drawIds?.length ?? 0;
  const models = p.exposed ? `${p.exposed} 个模型` : draws ? `${draws} 个图像模型` : "未暴露模型";
  return (
    <>
      {where} · {models}
      {today?.calls ? <span className="xl:hidden"> · 今天 {formatInt(today.calls)} 次 · {formatTokens(today.input + today.output)} token</span> : null}
      {today?.errors ? <> · {formatInt(today.errors)} 次失败</> : null}
    </>
  );
}

// one meter: its name, a thin bar and its share
function Meter({ name, share, title, danger }: { name: string; share: number; title: string; danger?: boolean }) {
  const s = Math.max(0, Math.min(1, share));
  return (
    <span className="grid w-24 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-1.5 gap-y-0.5" title={title}>
      <span className="truncate text-2xs text-muted-foreground">{name}</span>
      <span className={cn("text-2xs tabular-nums", danger || s >= 0.9 ? "text-destructive" : s >= 0.7 ? "text-warning" : "text-muted-foreground")}>{formatPct(s)}</span>
      <span className="col-span-2 h-1 overflow-hidden rounded-full bg-foreground/[.07]">
        <i className={cn("block h-full rounded-full", danger || s >= 0.9 ? "bg-destructive" : s >= 0.7 ? "bg-warning" : "bg-chart-1")} style={{ width: `${s * 100}%` }} />
      </span>
    </span>
  );
}

// ProviderFacts is what a row shows before its key and switch: the two
// fullest allowance windows or its budget as meters, what is wrong with
// it, its cost today, and a way to its requests
export function ProviderFacts({ p, today, allowances }: { p: Provider; today?: Slice; allowances: Allowance[] }) {
  const money = useMoney();
  const windows = allowances
    .flatMap((a) => a.windows.filter((w) => !w.text && !w.unlimited && !w.notReadSince).map((w) => ({ w, a })))
    .sort((x, y) => y.w.used - x.w.used)
    .slice(0, 2);
  const budget = p.budgets?.[0];
  const issues = issuesOf(p);
  return (
    <>
      <span className="flex items-center gap-3 max-lg:hidden">
        {windows.map(({ w, a }) => (
          <Meter key={`${a.user ?? ""}|${w.name}`} name={w.name} share={w.used / 100} title={`${a.name}${a.user ? ` · ${a.user}` : ""} · ${w.name} 已用 ${formatPct(w.used / 100)}${w.resetsAt ? ` · ${until.format(new Date(w.resetsAt))} 重置` : ""}`} />
        ))}
        {budget && !budget.unknown && (
          <Meter name={`${periodNames[budget.period] ?? ""}预算`} share={budget.usd ? budget.spent / budget.usd : 1} danger={budget.held} title={`已花 ${money(budget.spent)} / ${money(budget.usd)} · ${until.format(new Date(budget.reset))} 重置`} />
        )}
      </span>
      {issues.length > 0 && (
        <span className="max-w-40 truncate text-2xs text-warning max-sm:hidden" title={issues.join("\n")}>{issues[0]}{issues.length > 1 ? ` 等 ${issues.length} 项` : ""}</span>
      )}
      {/* today's calls, tokens and cost as columns, each in a slot of its
          own width on every row, so they line up down the list */}
      <span className="hidden items-center gap-3 text-xs tabular-nums xl:flex">
        <span className="w-14 text-right" title="今天的调用">{today?.calls ? `${formatInt(today.calls)} 次` : ""}</span>
        <span className="w-20 text-right text-muted-foreground" title="今天的 token">{today?.calls ? `${formatTokens(today.input + today.output)} token` : ""}</span>
      </span>
      {today?.cost ? <span className="w-16 text-right text-xs tabular-nums max-md:hidden" title="今天的费用">{money(today.cost, p.id)}</span> : <span className="hidden w-16 xl:block" />}
      {today?.calls ? (
        <Tooltip>
          <TooltipTrigger asChild>
            <Button variant="ghost" size="icon-sm" className="max-sm:hidden" asChild>
              <Link to={requestsHref({ period: "today", provider: p.id })} aria-label={`查看 ${p.name} 今天的请求`}><ListFilter /></Link>
            </Button>
          </TooltipTrigger>
          <TooltipContent>查看今天的请求</TooltipContent>
        </Tooltip>
      ) : (
        <span className="size-6 shrink-0 max-sm:hidden" />
      )}
    </>
  );
}
