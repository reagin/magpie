import { Fragment } from "react";
import { Copy, FileText, MoreHorizontal, Pencil, Trash2 } from "lucide-react";
import type { Group } from "@/api/groups.api";
import { ListRow, Tag } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import type { Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { routingName } from "@/constants/routings";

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

type Acts = { onEdit: () => void; onToggle: (on: boolean) => void; onCopy: () => void; onShare: () => void; onDelete: () => void };

// GroupRow is one routing group: its name and the id agents send, its
// members in order, how it routes, and its actions at the row's end.
export function GroupRow({ group: g, handle, onEdit, onToggle, onCopy, onShare, onDelete }: { group: Group; handle?: Handle } & Acts) {
  const name = g.name || g.id;
  const icon = <ProviderIcon name={g.memberInfo.find((m) => m.icon)?.icon} className="size-[22px]" />;
  return (
    <ListRow
      icon={handle ? handle(icon) : icon}
      name={<span className="font-semibold">{name}</span>}
      nameAside={<Tag mono>{g.ref}</Tag>}
      sub={<Chain g={g} />}
      end={
        <>
          <Tag className="max-sm:hidden">{routingName(g.routing)}</Tag>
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
