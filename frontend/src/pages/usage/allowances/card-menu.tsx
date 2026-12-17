import { Combine, EyeOff, MoreHorizontal, Rows3, Ungroup, UserX } from "lucide-react";
import { ProviderIcon } from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { windowName } from "@/utils/quota";
import { whoOf } from "./account-parts";
import { hideKey, rowKey, windowGroup, type CardGroup } from "./allowances.utils";

// Arrange is what a card's menu changes: cards or rows left out of the
// Overview, and a provider's cards shown inside another's (to "" on
// their own again)
export type Arrange = { hideCards: (keys: string[]) => void; hideRows: (keys: string[]) => void; bind: (from: string, to: string) => void };

function MoreButton({ name }: { name: string }) {
  return (
    <DropdownMenuTrigger asChild>
      <Button variant="ghost" size="icon-xs" aria-label={`${name} 更多操作`} title="更多操作" className="-my-1 -mr-1 text-text-faint hover:text-foreground">
        <MoreHorizontal />
      </Button>
    </DropdownMenuTrigger>
  );
}

// CardMenu is a provider's card's menu: leave the card out of the
// Overview, or one of its accounts, or a row of its windows; show a
// provider shown inside it on its own again; show it inside another card
export function CardMenu({ g, into, act }: { g: CardGroup; into: { provider: string; name: string; icon: string }[]; act: Arrange }) {
  const groups = [...new Set(g.subs.flatMap((a) => (a.error ? [] : a.windows.map(windowGroup))))];
  const keys = [...g.subs, ...g.bound.flat()].map(hideKey);
  return (
    <DropdownMenu>
      <MoreButton name={g.name} />
      <DropdownMenuContent align="end" className="min-w-44">
        <DropdownMenuItem onSelect={() => act.hideCards(keys)}>
          <EyeOff />
          从概览中隐藏
        </DropdownMenuItem>
        {g.subs.length > 1 && (
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>
              <UserX />
              隐藏一个账号
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent className="max-h-72 overflow-y-auto">
              {g.subs.map((a) => (
                <DropdownMenuItem key={hideKey(a)} onSelect={() => act.hideCards([hideKey(a)])}>
                  <span className="truncate">{whoOf(a)}</span>
                </DropdownMenuItem>
              ))}
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        )}
        {groups.length > 1 && (
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>
              <Rows3 />
              隐藏一行额度
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent>
              {groups.map((x) => (
                <DropdownMenuItem key={x} onSelect={() => act.hideRows([rowKey(g.provider, x)])}>
                  {windowName(x)}
                </DropdownMenuItem>
              ))}
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        )}
        {g.bound.length > 0 && <DropdownMenuSeparator />}
        {g.bound.map((subs) => (
          <DropdownMenuItem key={subs[0].provider} onSelect={() => act.bind(subs[0].provider, "")}>
            <Ungroup />
            单独显示 {subs[0].name}
          </DropdownMenuItem>
        ))}
        {!g.bound.length && into.length > 0 && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuSub>
              <DropdownMenuSubTrigger>
                <Combine />
                合并到
              </DropdownMenuSubTrigger>
              <DropdownMenuSubContent className="max-h-72 overflow-y-auto">
                {into.map((t) => (
                  <DropdownMenuItem key={t.provider} onSelect={() => act.bind(g.provider, t.provider)}>
                    <ProviderIcon name={t.icon} className="size-3.5" />
                    <span className="truncate">{t.name}</span>
                  </DropdownMenuItem>
                ))}
              </DropdownMenuSubContent>
            </DropdownMenuSub>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// SpentMenu is a spent-only card's menu: leave it out of the Overview
export function SpentMenu({ name, onHide }: { name: string; onHide: () => void }) {
  return (
    <DropdownMenu>
      <MoreButton name={name} />
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={onHide}>
          <EyeOff />
          从概览中隐藏
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
