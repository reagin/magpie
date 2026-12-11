import { useMutation, useQuery } from "@tanstack/react-query";
import { LogOut, Monitor, Moon, Sun, UserRound } from "lucide-react";
import type { Theme } from "@/api/appearance.api";
import { getSession, signOut } from "@/api/session.api";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useLookSave } from "@/hooks/use-settings";
import { queryClient, sessionKey } from "@/lib/query-client";
import { useAppearance } from "@/providers/appearance";

export function AccountMenu() {
  const { theme } = useAppearance();
  const saveLook = useLookSave();
  const session = useQuery({ queryKey: sessionKey, queryFn: getSession });
  const out = useMutation({
    mutationFn: signOut,
    onSettled: () => {
      queryClient.clear();
      queryClient.setQueryData(sessionKey, null);
    },
  });
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon" aria-label="账号与外观">
          <UserRound className="size-4" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-48">
        <DropdownMenuLabel className="truncate text-xs font-normal text-muted-foreground">{session.data?.user ?? "—"}</DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuLabel className="text-xs font-normal text-muted-foreground">外观</DropdownMenuLabel>
        <DropdownMenuRadioGroup value={theme} onValueChange={(t) => saveLook({ theme: t as Theme })}>
          <DropdownMenuRadioItem value="system"><Monitor className="size-4" />跟随系统</DropdownMenuRadioItem>
          <DropdownMenuRadioItem value="light"><Sun className="size-4" />浅色</DropdownMenuRadioItem>
          <DropdownMenuRadioItem value="dark"><Moon className="size-4" />深色</DropdownMenuRadioItem>
        </DropdownMenuRadioGroup>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => out.mutate()}>
          <LogOut className="size-4" />退出登录
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
