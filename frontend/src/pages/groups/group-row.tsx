import { Fragment } from "react";
import { Link } from "react-router";
import { Copy, FileText, Grid2x2Plus, ListFilter, MoreHorizontal, Trash2 } from "lucide-react";
import type { Group, GroupSaving } from "@/api/groups.api";
import { ListRow, Tag } from "@/components/list";
import { NameLink, type Opener } from "@/components/name-link";
import { Sparkline } from "@/components/sparkline";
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
// the provider, which opens its editor, then the model
function Chain({ g, openProvider }: { g: Group; openProvider?: Opener }) {
  if (!g.members.length) return <>没有成员</>;
  return (
    <>
      {g.memberInfo.map((m, i) => (
        <Fragment key={m.id}>
          {i > 0 && <span className="text-text-faint"> → </span>}
          <span className={m.ready ? "" : "line-through decoration-text-faint"}>
            <NameLink onOpen={m.group ? undefined : openProvider?.(m.provider)}>{m.name || m.provider}</NameLink>{" "}
            <span className="text-text-secondary">{m.model || m.id}</span>
          </span>
        </Fragment>
      ))}
    </>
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

type Acts = { openProvider?: Opener; onEdit: () => void; onToggle: (on: boolean) => void; onCopy: () => void; onShare: () => void; onDelete: () => void };

// GroupRow is one routing group: its name, the id agents send and its
// state, its members in order, then its tokens over two weeks, what it
// saved this week, how it routes, its requests, its more menu and its
// switch, in the order every list row has them; a click opens its editor.
export function GroupRow({ group: g, handle, tokens, saving, openProvider, onEdit, onToggle, onCopy, onShare, onDelete }: { group: Group; handle?: Handle; tokens?: number[]; saving?: GroupSaving } & Acts) {
  const money = useMoney();
  const name = g.name || g.id;
  const state = stateOf(g);
  const saved = saving ? Math.max(0, saving.alone - saving.cost) : 0;
  // a group is no provider, so it wears the page's own mark, not a
  // member's logo
  const icon = (
    <span className="grid size-[22px] place-items-center text-muted-foreground">
      <Grid2x2Plus className="size-[18px]" strokeWidth={1.7} aria-hidden />
    </span>
  );
  return (
    <ListRow
      icon={handle ? handle(icon) : icon}
      onOpen={onEdit}
      name={name}
      nameAside={
        <>
          <Tag mono className="max-sm:hidden">{g.ref}</Tag>
          {state && <Tag className={cn("h-4 max-sm:hidden", state.warn && "text-warning ring-warning/40")}>{state.text}</Tag>}
        </>
      }
      sub={<Chain g={g} openProvider={openProvider} />}
      end={
        <>
          {tokens?.some(Boolean) && (
            <Sparkline
              values={tokens}
              className="max-md:hidden"
              label={`近两周 ${formatTokens(tokens.reduce((a, v) => a + v, 0))} token`}
              title={`近两周 ${formatTokens(tokens.reduce((a, v) => a + v, 0))} token · 最多一天 ${formatTokens(Math.max(...tokens))}`}
            />
          )}
          {saved > 0 && (
            <span className="w-20 text-right text-xs tabular-nums max-md:hidden" title={`7 天实际 ${money(saving!.cost)}，都用 ${saving!.member} 则 ${money(saving!.alone)} · ${formatInt(saving!.calls)} 次调用`}>
              省 {money(saved)}
            </span>
          )}
          <Tag className="max-sm:hidden">{routingName(g.routing)}</Tag>
          {tokens?.some(Boolean) && (
            <Tooltip>
              <TooltipTrigger asChild>
                <Button variant="ghost" size="icon-sm" className="max-sm:hidden" asChild>
                  <Link to={requestsHref({ period: "7d", model: g.ref })} aria-label={`查看 ${name} 的请求`}><ListFilter /></Link>
                </Button>
              </TooltipTrigger>
              <TooltipContent>查看近 7 天的请求</TooltipContent>
            </Tooltip>
          )}
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`${name} 更多操作`}><MoreHorizontal /></Button>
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
