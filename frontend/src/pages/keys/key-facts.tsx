import { Link } from "react-router";
import { ListFilter } from "lucide-react";
import type { GatewayKey, KeyUse } from "@/api/caller-keys.api";
import { Readout } from "@/components/readout";
import { Tag } from "@/components/list";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatPct, formatTokens } from "@/utils/format";
import { requestsHref } from "@/utils/links";

const day = 86_400_000;
const date = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" });
const at = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

// a limit's period in words
function periodOf(u: KeyUse): string {
  switch (u.period) {
    case "day":
      return "每天";
    case "week":
      return "每周";
    case "month":
      return "每月";
    case "days":
      return `每 ${u.days ?? 1} 天`;
    case "hours":
      return `每 ${u.hours ?? 1} 小时`;
    case "account":
      return "随账号窗口";
    default:
      return "累计";
  }
}

// how much of a limit is used: of its cost cap where it has one, else of
// its tokens
export function shareOf(u: KeyUse): number {
  if (u.spent) return 1;
  if (u.costLimit) return u.cost / u.costLimit;
  if (u.tokenLimit) return u.tokens / u.tokenLimit;
  return 0;
}

// whether a key's end is past, or within a week
export const expired = (k: GatewayKey) => !!k.expires && new Date(k.expires).getTime() <= Date.now();
export const expiring = (k: GatewayKey) => !!k.expires && !expired(k) && new Date(k.expires).getTime() - Date.now() < 7 * day;

// KeyTags is what a key may do beyond calling every model, and its end:
// held to some models or accounts, its MCP servers, reading allowances,
// only reading, the browser, the admin API, memory
export function KeyTags({ k }: { k: GatewayKey }) {
  const tags: { text: string; warn?: boolean }[] = [];
  if (expired(k)) tags.push({ text: "已过期", warn: true });
  else if (k.expires) tags.push({ text: `${date.format(new Date(k.expires))} 到期`, warn: expiring(k) });
  if (k.models?.length) tags.push({ text: `限 ${k.models.length} 个模型` });
  if (k.accounts?.length) tags.push({ text: `限 ${k.accounts.length} 个账号` });
  if (k.mcp?.length) tags.push({ text: `MCP ${k.mcp.length} 个` });
  if (k.readOnly) tags.push({ text: "只读" });
  if (k.admin) tags.push({ text: "管理接口" });
  if (k.quotas) tags.push({ text: "可读额度" });
  if (k.browser) tags.push({ text: "浏览器" });
  if (k.memory) tags.push({ text: "记忆" });
  if (!tags.length) return null;
  return (
    <span className="flex min-w-0 shrink items-center gap-1 overflow-hidden max-sm:hidden">
      {tags.slice(0, 3).map((t) => <Tag key={t.text} className={cn("h-4 shrink-0", t.warn && "text-warning ring-warning/40")}>{t.text}</Tag>)}
      {tags.length > 3 && <span className="shrink-0 text-2xs text-text-faint" title={tags.slice(3).map((t) => t.text).join("、")}>+{tags.length - 3}</span>}
    </span>
  );
}

// KeyEnd is what a key's row shows before its actions: its first limit as
// a meter, its cost this month, and a way to its requests
export function KeyEnd({ k }: { k: GatewayKey }) {
  const money = useMoney();
  const u = k.used;
  const share = u ? Math.min(1, shareOf(u)) : 0;
  const tone = u?.spent || share >= 0.9 ? "bad" : share >= 0.7 ? "warn" : "";
  return (
    <>
      {u && (u.costLimit || u.tokenLimit) ? (
        <span
          className="grid w-28 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-1.5 gap-y-0.5 max-md:hidden"
          title={`${periodOf(u)}限额：${u.costLimit ? `${money(u.cost)} / ${money(u.costLimit)}` : `${formatTokens(u.tokens)} / ${formatTokens(u.tokenLimit)} token`} · ${at.format(new Date(u.reset))} 重置${(k.usedAll?.length ?? 0) > 1 ? ` · 共 ${k.usedAll!.length} 条限额` : ""}`}
        >
          <span className="truncate text-2xs text-muted-foreground">{periodOf(u)}限额</span>
          <span className={cn("text-2xs tabular-nums", tone === "bad" ? "text-destructive" : tone === "warn" ? "text-warning" : "text-muted-foreground")}>{u.spent ? "已用完" : formatPct(share)}</span>
          <span className="col-span-2 h-1 overflow-hidden rounded-full bg-foreground/[.07]">
            <i className={cn("block h-full rounded-full", tone === "bad" ? "bg-destructive" : tone === "warn" ? "bg-warning" : "bg-chart-1")} style={{ width: `${share * 100}%` }} />
          </span>
        </span>
      ) : null}
      {k.spend?.today.calls ? (
        <Tooltip>
          <TooltipTrigger asChild>
            <Button variant="ghost" size="icon-sm" className="max-sm:hidden" asChild>
              <Link to={requestsHref({ period: "today", callerKey: k.id })} aria-label={`查看 ${k.name} 今天的请求`}><ListFilter /></Link>
            </Button>
          </TooltipTrigger>
          <TooltipContent>查看今天的请求</TooltipContent>
        </Tooltip>
      ) : null}
    </>
  );
}

// KeysSummary is the keys at a glance: how many are on, what they were
// used for today and cost this month, the tokens since they were made,
// and those near a limit or their end.
export function KeysSummary({ keys }: { keys: GatewayKey[] }) {
  const money = useMoney();
  const on = keys.filter((k) => !k.off && !expired(k)).length;
  const sum = (f: (k: GatewayKey) => number) => keys.reduce((a, k) => a + f(k), 0);
  const today = sum((k) => k.spend?.today.calls ?? 0);
  const month = sum((k) => k.spend?.month.cost ?? 0);
  const total = sum((k) => k.spend?.total.tokens ?? 0);
  const limited = keys.filter((k) => k.used && (k.used.costLimit || k.used.tokenLimit));
  const tight = limited.filter((k) => shareOf(k.used!) >= 0.7);
  // the ended first, then those ending soonest
  const ending = [...keys.filter(expired), ...keys.filter(expiring).sort((a, b) => Date.parse(a.expires!) - Date.parse(b.expires!))];
  const top = [...keys].sort((a, b) => (b.spend?.month.cost ?? 0) - (a.spend?.month.cost ?? 0))[0];
  return (
    <div className="@container overflow-hidden rounded-card border bg-card">
      <div className="grid grid-cols-2 gap-px bg-hairline *:bg-card @xl:grid-cols-3 @5xl:grid-cols-6">
        <Readout value={`${formatInt(on)} / ${formatInt(keys.length)}`} label="可用密钥" sub={keys.length - on ? `${formatInt(keys.length - on)} 个已关闭或过期` : "全部可用"} />
        <Readout value={formatInt(today)} label="今天调用" sub="经网关密钥的调用" />
        <Readout value={money(month)} label="本月费用" sub={top?.spend?.month.cost ? `最多：${top.name || "未命名"}` : "本月还没有花费"} />
        <Readout value={formatTokens(total)} label="累计 TOKEN" sub="创建以来" />
        <Readout value={formatInt(limited.length)} label="设了限额" tone={tight.length ? "warn" : undefined} sub={tight.length ? `${formatInt(tight.length)} 个用了七成以上` : limited.length ? "都还有余量" : "都不限额"} />
        <Readout value={formatInt(ending.length)} label="到期提醒" tone={ending.some(expired) ? "bad" : ending.length ? "warn" : undefined} sub={ending.length ? `${ending[0].name || "未命名"}${expired(ending[0]) ? " 已过期" : " 一周内到期"}` : "一周内没有到期的"} />
      </div>
    </div>
  );
}
