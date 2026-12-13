import { Fragment } from "react";
import { Link } from "react-router";
import { Copy, FileText, ListFilter, MoreHorizontal, Pencil, Trash2 } from "lucide-react";
import type { Group, GroupSaving } from "@/api/groups.api";
import { ListRow, Tag } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import type { Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { routingName } from "@/constants/routings";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatInt, formatTokens } from "@/utils/format";
import { requestsHref } from "@/utils/links";

// the members in the order they are tried, as magpie's rows chain them:
// the provider, then the model
function Chain({ g }: { g: Group }) {
  if (!g.members.length) return <>没有成员</>;
  return (
    <>
      {g.memberInfo.map((m, i) => (
        <Fragment key={m.id}>
          {i > 0 && <span className="text-text-faint"> → </span>}
          <span className={m.ready ? "" : "line-through decoration-text-faint"}>
            <span>{m.name || m.provider} </span>
            <span className="text-text-secondary">{m.model || m.id}</span>
          </span>
        </Fragment>
      ))}
    </>
  );
}

// a group's tokens a day over the last two weeks, as a line, its last
// day a dot; the total on hover
function Spark({ days }: { days: number[] }) {
  const max = Math.max(1, ...days);
  const w = 72;
  const h = 20;
  const x = (i: number) => (i / Math.max(1, days.length - 1)) * w;
  const y = (v: number) => h - 2 - (v / max) * (h - 4);
  const total = days.reduce((a, v) => a + v, 0);
  return (
    <svg width={w} height={h} viewBox={`0 0 ${w} ${h}`} className="shrink-0 overflow-visible max-md:hidden" role="img" aria-label={`近两周 ${formatTokens(total)} token`}>
      <title>{`近两周 ${formatTokens(total)} token · 最多一天 ${formatTokens(max)}`}</title>
      <polyline points={days.map((v, i) => `${x(i)},${y(v)}`).join(" ")} fill="none" className="stroke-chart-1" strokeWidth={1.5} strokeLinejoin="round" />
      <circle cx={x(days.length - 1)} cy={y(days.at(-1) ?? 0)} r={2} className="fill-chart-1" />
    </svg>
  );
}

// a group's state in a word, where it is not simply on and ready
function stateOf(g: Group): { text: string; warn?: boolean } | null {
  if (g.disabled) return { text: "已关闭" };
  if (!g.ready) return { text: "没有可用成员", warn: true };
  const down = g.memberInfo.filter((m) => !m.ready).length;
  if (down) return { text: `${down} 个成员不可用`, warn: true };
  if (g.hidden) return { text: "不在模型列表中" };
  return null;
}

type Acts = { onEdit: () => void; onToggle: (on: boolean) => void; onCopy: () => void; onShare: () => void; onDelete: () => void };

// GroupRow is one routing group: its name, the id agents send and its
// state, its members in order, then its tokens over two weeks, what it
// saved this week, how it routes, its requests and its actions.
export function GroupRow({ group: g, handle, tokens, saving, onEdit, onToggle, onCopy, onShare, onDelete }: { group: Group; handle?: Handle; tokens?: number[]; saving?: GroupSaving } & Acts) {
  const money = useMoney();
  const name = g.name || g.id;
  const state = stateOf(g);
  const saved = saving ? Math.max(0, saving.alone - saving.cost) : 0;
  const icon = <ProviderIcon name={g.memberInfo.find((m) => m.icon)?.icon} className="size-[22px]" />;
  return (
    <ListRow
      icon={handle ? handle(icon) : icon}
      name={<span className="font-semibold">{name}</span>}
      nameAside={
        <>
          <Tag mono className="max-sm:hidden">{g.ref}</Tag>
          {state && <Tag className={cn("h-4 max-sm:hidden", state.warn && "text-warning ring-warning/40")}>{state.text}</Tag>}
        </>
      }
      sub={<Chain g={g} />}
      end={
        <>
          {tokens?.some(Boolean) && <Spark days={tokens} />}
          {saved > 0 && (
            <span className="w-20 text-right text-xs tabular-nums max-md:hidden" title={`7 天实际 ${money(saving!.cost)}，都用 ${saving!.member} 则 ${money(saving!.alone)} · ${formatInt(saving!.calls)} 次调用`}>
              省 {money(saved)}
            </span>
          )}
          <Tag className="max-sm:hidden">{routingName(g.routing)}</Tag>
          {tokens?.some(Boolean) && (
            <Tooltip>
              <TooltipTrigger asChild>
                <Button variant="ghost" size="icon" className="max-sm:hidden" asChild>
                  <Link to={requestsHref({ period: "7d", model: g.ref })} aria-label={`查看 ${name} 的请求`}><ListFilter /></Link>
                </Button>
              </TooltipTrigger>
              <TooltipContent>查看近 7 天的请求</TooltipContent>
            </Tooltip>
          )}
          <Button variant="ghost" size="icon" aria-label={`编辑 ${name}`} title="编辑" onClick={onEdit}><Pencil /></Button>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon" aria-label={`${name} 更多操作`}><MoreHorizontal /></Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={onCopy} title={`复制 ${name}，连同其模型、路由方式和规则，排在它之后`}><Copy />复制</DropdownMenuItem>
              <DropdownMenuItem onSelect={onShare} title="复制为可粘贴到另一个 magpie 的文字：模型、路由方式和规则，不含密钥"><FileText />复制为文字</DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem variant="destructive" onSelect={onDelete}><Trash2 />删除</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <Switch checked={!g.disabled} aria-label={`启用 ${name}`} onCheckedChange={onToggle} />
        </>
      }
    />
  );
}
