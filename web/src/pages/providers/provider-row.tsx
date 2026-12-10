import type { ReactNode } from "react";
import { MoreHorizontal, Pencil, Trash2 } from "lucide-react";
import type { Provider } from "@/api/providers.api";
import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark, type Status } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

function state(p: Provider): { status: Status; text: string } {
  if (p.off) return { status: "off", text: "已关闭" };
  if (!p.ready) return { status: "fail", text: p.account ? "未登录" : "缺少密钥" };
  if (p.listError) return { status: "warn", text: "模型列表读取失败" };
  return { status: "ok", text: "可用" };
}

// where its requests go, as the row names it: the account, else the host
function where(p: Provider): string {
  const user = p.account?.logins?.find((l) => l.active)?.user ?? p.account?.user;
  if (user) return user;
  const keys = p.keyList?.length ?? 0;
  if (keys > 1) return `${p.host} · ${keys} 个密钥`;
  return p.host || p.key.masked;
}

type Props = {
  provider: Provider;
  grip?: ReactNode;
  onOpen: () => void;
  onToggle: (on: boolean) => void;
  onDelete: () => void;
};

export function ProviderRow({ provider: p, grip, onOpen, onToggle, onDelete }: Props) {
  const st = state(p);
  return (
    <div className="group flex min-h-11 items-center gap-3 px-3 hover:bg-accent" onClick={onOpen}>
      {grip && <span onClick={(e) => e.stopPropagation()}>{grip}</span>}
      <ProviderIcon name={p.icon} />
      <div className="flex min-w-0 flex-1 flex-col py-1.5 sm:flex-row sm:items-center sm:gap-3">
        <button type="button" className="min-w-0 cursor-pointer truncate text-left text-base font-medium outline-none focus-visible:underline sm:w-48 sm:flex-none" onClick={(e) => { e.stopPropagation(); onOpen(); }}>
          {p.name || p.id}
        </button>
        <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground" title={where(p)}>{where(p)}</span>
      </div>
      <span className="flex w-28 shrink-0 items-center gap-1.5 text-xs text-muted-foreground max-sm:hidden">
        <StatusMark status={st.status} />
        <span className="truncate">{st.text}</span>
      </span>
      <span className="w-16 shrink-0 text-right text-xs text-muted-foreground tabular-nums max-md:hidden">{p.exposed} 个模型</span>
      <span onClick={(e) => e.stopPropagation()} className="flex items-center gap-1">
        <Tooltip>
          <TooltipTrigger asChild>
            <span className="inline-flex">
              <Switch checked={!p.off} onCheckedChange={onToggle} aria-label={`${p.name} 启用`} />
            </span>
          </TooltipTrigger>
          <TooltipContent>{p.off ? "启用" : "关闭"}</TooltipContent>
        </Tooltip>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label={`${p.name} 更多操作`}>
              <MoreHorizontal className="size-4" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem onSelect={onOpen}><Pencil className="size-4" />编辑</DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={onDelete}><Trash2 className="size-4" />删除</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </span>
    </div>
  );
}
