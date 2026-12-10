import type { ReactNode } from "react";
import { MoreHorizontal, Pencil, Trash2 } from "lucide-react";
import { routings, type Group } from "@/api/groups.api";
import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";

function Icons({ g }: { g: Group }) {
  const icons = [...new Set(g.memberInfo.map((m) => m.icon).filter(Boolean))] as string[];
  return (
    <span className="flex w-20 shrink-0 items-center max-sm:hidden">
      {icons.slice(0, 4).map((i, n) => (
        <span key={i} className="-ml-1 flex size-5 items-center justify-center rounded-full bg-card ring-1 ring-border first:ml-0" style={{ zIndex: 4 - n }}>
          <ProviderIcon name={i} className="size-3.5" />
        </span>
      ))}
      {icons.length > 4 && <span className="ml-1 text-2xs text-muted-foreground tabular-nums">+{icons.length - 4}</span>}
    </span>
  );
}

export function GroupRow({ group: g, grip, onOpen, onDelete }: { group: Group; grip?: ReactNode; onOpen: () => void; onDelete: () => void }) {
  const routing = routings.find((r) => r.value === (g.routing || "order"))?.label ?? g.routing;
  const ready = g.memberInfo.filter((m) => m.ready).length;
  return (
    <div className="flex min-h-11 items-center gap-3 px-3 hover:bg-accent" onClick={onOpen}>
      {grip && <span onClick={(e) => e.stopPropagation()}>{grip}</span>}
      <div className="flex min-w-0 flex-1 flex-col py-1.5 sm:flex-row sm:items-center sm:gap-3">
        <button type="button" className="min-w-0 cursor-pointer truncate text-left text-base font-medium outline-none focus-visible:underline sm:w-48 sm:flex-none" onClick={(e) => { e.stopPropagation(); onOpen(); }}>
          {g.name || g.id}
        </button>
        <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground">{g.ref}</span>
      </div>
      <Icons g={g} />
      <span className="w-20 shrink-0 truncate text-xs text-muted-foreground max-md:hidden">{routing}</span>
      <span className="flex w-24 shrink-0 items-center gap-1.5 text-xs text-muted-foreground tabular-nums max-sm:hidden">
        <StatusMark status={g.disabled ? "off" : g.ready ? "ok" : "fail"} />
        {ready}/{g.members.length} 个可用
      </span>
      <span onClick={(e) => e.stopPropagation()}>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label={`${g.name || g.id} 更多操作`}>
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
