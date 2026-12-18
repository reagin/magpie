import type { ReactNode } from "react";
import { Link } from "react-router";
import { ListFilter } from "lucide-react";
import type { Allowance, QuotaWindow, Slice } from "@/api/usage.api";
import type { KeyRest, Provider } from "@/api/providers.api";
import { Tag } from "@/components/list";
import { QuotaMeter } from "@/components/quota-meter";
import type { Status } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatTokens } from "@/utils/format";
import { requestsHref } from "@/utils/links";
import { atOf, planName, windowElapsed, windowLength, windowLines, windowName } from "@/utils/quota";

const billingNames: Record<string, string> = { plan: "套餐", payg: "按量", mixed: "混合计费" };
const periodNames: Record<string, string> = { day: "每天", week: "每周", month: "每月" };
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
const DAY = 86_400_000;

// Issue is what keeps a provider from serving (fail), or will soon (warn)
export type Issue = { text: string; tone: "fail" | "warn" };

// the account the agent is signed in to now
function activeLogin(p: Provider) {
  return p.account?.logins?.find((l) => l.active);
}

// cardOf is the allowance card a provider's row speaks for: its account
// signed in to now, else its first that is on
export function cardOf(p: Provider, cards: Allowance[]): Allowance | undefined {
  const user = activeLogin(p)?.user ?? p.account?.user;
  return (user ? cards.find((a) => a.user === user) : undefined) ?? cards.find((a) => !a.off) ?? cards[0];
}

// when a time comes: its hour on the same day, else its day and hour
function whenOf(t: number) {
  return new Date(t).toDateString() === new Date().toDateString() ? clock.format(t) : atOf(t);
}

// when each key's or account's rest in force ends: the latest of its rests
function restsEnding(p: Provider): number[] {
  const now = Date.now();
  const end = (rs: (KeyRest | undefined)[]) => Math.max(0, ...rs.map((r) => (r ? new Date(r.until).getTime() : 0)));
  return [...p.keyList.map((k) => end([k.rest, ...(k.rests ?? [])])), ...Object.values(p.accountRests ?? {}).map(end)].filter((t) => t > now);
}

// issuesOf is what is wrong with a provider, the worst first: not signed
// in or no key, a sign-in to renew, a plan ended or ending within a week
// (one that renews by itself isn't), a proxy gone, a budget or allowance
// spent, keys or accounts resting, no models given the agents. card is
// its row's allowance card (cardOf), when read.
export function issuesOf(p: Provider, card?: Allowance): Issue[] {
  if (p.off) return [];
  const out: Issue[] = [];
  const login = activeLogin(p);
  if (!p.ready) out.push({ text: p.account ? "未登录" : "缺少密钥", tone: "fail" });
  else if (login?.lapsed) out.push({ text: "需要重新登录", tone: "fail" });
  const until = login?.until ?? card?.until;
  if (until && card?.renew !== "auto") {
    const left = new Date(until).getTime() - Date.now();
    if (left <= 0) out.push({ text: "已到期", tone: "fail" });
    else if (left <= 7 * DAY) out.push({ text: `${Math.ceil(left / DAY)} 天后到期`, tone: "warn" });
  }
  if (p.proxyGone) out.push({ text: `代理 ${p.proxyGone} 不在这台电脑`, tone: "fail" });
  if (p.budgets?.some((b) => b.held)) out.push({ text: "预算已用完", tone: "warn" });
  if (card?.held) out.push({ text: "额度已用完", tone: "warn" });
  const rests = restsEnding(p);
  if (rests.length === 1) out.push({ text: `${whenOf(rests[0])} 恢复`, tone: "warn" });
  else if (rests.length) out.push({ text: `${rests.length} 个${p.account ? "账号" : " Key "}休息中`, tone: "warn" });
  if (p.ready && !p.exposed && !p.drawIds?.length) out.push({ text: "未暴露模型", tone: "warn" });
  return out;
}

// windowsOf are the windows a row shows of its card, at most two, the
// shorter first so each keeps its column down the list whatever is used:
// none that is text, a pool's beside the account's own, or unlimited
export function windowsOf(card?: Allowance): QuotaWindow[] {
  const len = (w: QuotaWindow) => windowLength(w) ?? Infinity;
  return (card?.windows ?? []).filter((w) => !w.text && !w.aside && !w.unlimited).sort((a, b) => len(a) - len(b)).slice(0, 2);
}

// statusOf is the row's state mark: off, failing, warned of (an issue,
// or a window used 90% or more), else ok
export function statusOf(p: Provider, issues: Issue[], windows: QuotaWindow[]): Status {
  if (p.off) return "off";
  if (issues.some((i) => i.tone === "fail")) return "fail";
  if (issues.length || windows.some((w) => !w.notReadSince && w.used >= 90)) return "warn";
  return "ok";
}

// ProviderTags is the tag after a provider's name: a subscription's plan
// (Plus), else how it bills, and its rate now when not the list price
export function ProviderTags({ p, card }: { p: Provider; card?: Allowance }) {
  const plan = activeLogin(p)?.plan ?? p.account?.plan ?? card?.plan;
  const billing = plan && (p.account || p.billingKind === "plan") ? planName(plan) : p.billingKind ? billingNames[p.billingKind] : "";
  const rate = p.rateNow && Math.abs(p.rateNow - 1) > 0.001 ? `现价 ${Number(p.rateNow.toFixed(2))}×` : "";
  if (!billing && !rate) return null;
  return (
    <span className="flex shrink-0 items-center gap-1 max-sm:hidden">
      {billing && <Tag className="h-4">{billing}</Tag>}
      {rate && <Tag className="h-4">{rate}</Tag>}
    </span>
  );
}

// modelsOf is how many models a provider gives the agents (its picks, or
// what of the vendor's list it serves), or, giving only image models, how
// many of those; nothing when none, which issuesOf says
export function modelsOf(p: Provider): string {
  const draws = p.drawIds?.length ?? 0;
  return p.exposed ? `${p.exposed} 个模型` : draws ? `${draws} 个图像模型` : "";
}

// SubLine is the row's second line: the account it uses, or where its
// requests go, and how many models it gives, then the worst of its issues
// in that issue's colour, all of them on hover when there are more. The
// account is cut short first.
export function SubLine({ p, issues = [] }: { p: Provider; issues?: Issue[] }) {
  const where = activeLogin(p)?.user ?? p.account?.user ?? p.host;
  const models = modelsOf(p);
  const first = issues[0];
  return (
    <span className="flex min-w-0 items-baseline gap-1">
      <span className="min-w-0 truncate">{where}</span>
      {models && <span className="shrink-0">{where ? "· " : ""}{models}</span>}
      {p.off ? (
        <span className="shrink-0">· 已关闭</span>
      ) : first ? (
        <span className={cn("shrink-0", first.tone === "fail" ? "text-destructive" : "text-warning")} title={issues.length > 1 ? issues.map((i) => i.text).join("\n") : undefined}>
          · {first.text}{issues.length > 1 ? ` 等 ${issues.length} 项` : ""}
        </span>
      ) : null}
    </span>
  );
}

// a window's hover, and how old the reading is when it stands in for one
// that failed
function windowTitle(w: QuotaWindow, card: Allowance) {
  const lines = windowLines(w);
  if (card.readError) lines.push(`没有读到最新的额度，显示的是${card.asOf ? ` ${atOf(card.asOf)} ` : "上次"}读到的`);
  return lines.join("\n");
}

// what a row's meter slot holds: its windows, a card that couldn't be
// read, its budget, or, while allowances are read, the shape of them
type MeterKind = "windows" | "error" | "budget" | "loading" | null;

function meterKind(p: Provider, card: Allowance | undefined, loading?: boolean): MeterKind {
  if (windowsOf(card).length) return "windows";
  if (card?.error && !card.balance) return "error";
  const budget = p.budgets?.[0];
  if (budget && !budget.unknown) return "budget";
  if (loading && p.account && !p.off) return "loading";
  return null;
}

// how many meters a row's slot holds
function meterCount(p: Provider, card: Allowance | undefined, loading?: boolean): number {
  const kind = meterKind(p, card, loading);
  return kind === "windows" ? windowsOf(card).length : kind === "loading" ? 2 : kind ? 1 : 0;
}

// showsKey is whether a row shows its key's mask: a provider of keys with
// one set, not one an account signs in to
export function showsKey(p: Provider): boolean {
  return p.key.set && !activeLogin(p)?.user;
}

// Columns are the row's end columns some row of the list fills: each
// takes its width on every row so they line up down the list, and one
// that no row fills takes none (meters: how many meters the fullest slot
// holds)
export type Columns = { meters: number; today: boolean; cost: boolean; key: boolean };

// columnsOf are the columns the rows fill, read from every provider, not
// only those a search shows, so a search doesn't move them
export function columnsOf(rows: { p: Provider; today?: Slice; card?: Allowance }[], loading?: boolean): Columns {
  return {
    meters: Math.max(0, ...rows.map(({ p, card }) => meterCount(p, card, loading))),
    today: rows.some(({ today }) => !!today?.calls),
    cost: rows.some(({ today }) => !!today?.cost),
    key: rows.some(({ p }) => showsKey(p)),
  };
}

// ProviderFacts is what a row shows before its key and switch, in the
// columns the list's rows fill (cols): its allowance windows (its budget,
// for a provider of keys) as meters, today's calls, tokens and cost, and
// a way to its requests. loading: its allowances are still being read.
export function ProviderFacts({ p, today, card, loading, cols }: { p: Provider; today?: Slice; card?: Allowance; loading?: boolean; cols: Columns }) {
  const money = useMoney();
  const budget = p.budgets?.[0];
  let meters: ReactNode = null;
  switch (meterKind(p, card, loading)) {
    case "windows":
      meters = windowsOf(card).map((w) => <QuotaMeter key={w.name} name={windowName(w.name)} share={w.notReadSince ? null : w.used / 100} elapsed={windowElapsed(w)} title={windowTitle(w, card!)} />);
      break;
    case "error":
      meters = <QuotaMeter name="额度" share={null} title={`暂时无法获取额度：${card!.error}`} />;
      break;
    case "budget":
      meters = <QuotaMeter name={`${periodNames[budget!.period] ?? ""}预算`} share={budget!.usd ? budget!.spent / budget!.usd : 1} danger={budget!.held} title={`已花 ${money(budget!.spent)} / ${money(budget!.usd)} · ${atOf(budget!.reset)} 重置`} />;
      break;
    case "loading":
      meters = Array.from({ length: cols.meters }, (_, i) => (
        <span key={i} aria-hidden className="flex flex-col gap-1">
          <span className="skeleton h-2 w-10" />
          <span className="skeleton h-1" />
        </span>
      ));
      break;
  }
  return (
    <>
      {/* as many columns of one width as the fullest row has meters, empty
          where a row has none, so each window keeps its place down the list */}
      {cols.meters > 0 && <span className={cn("grid items-center gap-3 max-lg:hidden", cols.meters > 1 ? "grid-cols-[6rem_6rem]" : "grid-cols-[6rem]")}>{meters}</span>}
      {/* today's calls and tokens, and its cost, each in a slot of its own
          width on every row while some row has them */}
      {cols.today && (
        <span className="hidden items-center gap-3 text-xs tabular-nums xl:flex">
          <span className="w-14 text-right" title="今天的调用">{today?.calls ? `${formatInt(today.calls)} 次` : ""}</span>
          <span className="w-20 text-right text-muted-foreground" title="今天的 token">{today?.calls ? `${formatTokens(today.input + today.output)} token` : ""}</span>
        </span>
      )}
      {cols.cost && <span className="w-16 text-right text-xs tabular-nums max-md:hidden" title={today?.cost ? "今天的费用" : undefined}>{today?.cost ? money(today.cost, p.id) : ""}</span>}
      {cols.today && (today?.calls ? (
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
      ))}
    </>
  );
}
