import { useMutation, useQuery } from "@tanstack/react-query";
import type { Theme } from "@/api/appearance.api";
import { getSession, signOut } from "@/api/session.api";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useLookSave, useSettings } from "@/hooks/use-settings";
import { useSettingsDialog } from "@/hooks/use-settings-dialog";
import { queryClient, sessionKey } from "@/lib/query-client";
import { useAppearance } from "@/providers/appearance";
import { cn } from "cn";

const themes: { value: Theme; label: string }[] = [
  { value: "system", label: "跟随系统" },
  { value: "light", label: "浅色" },
  { value: "dark", label: "深色" },
];

// the keys that open the settings, as this computer writes them
export const settingsKeys = /Mac|iPhone|iPad/.test(navigator.userAgent) ? ["⌘", ","] : ["Ctrl", ","];

// Avatar is the signed-in account's first letter in a ring
function Avatar({ name, className }: { name: string; className?: string }) {
  return (
    <span aria-hidden className={cn("grid shrink-0 place-items-center rounded-full border border-border bg-card font-semibold text-text-secondary uppercase", className)}>
      {name.slice(0, 1) || "?"}
    </span>
  );
}

// where the gateway answers, from its settings, and which magpie it is:
// a green dot while the page can reach it
function GatewayLine() {
  const q = useSettings();
  const addr = q.data?.gateway.replace(/^https?:\/\//, "") ?? "";
  return (
    <span className="flex min-w-0 items-center gap-1.5 text-sub text-muted-foreground" title={q.data?.gateway}>
      <span className={cn("size-1.5 shrink-0 rounded-full", q.isError ? "bg-destructive" : q.data ? "bg-success" : "bg-text-faint")} aria-hidden />
      <span className="truncate">网关 {addr || "—"}{q.data?.version && ` · ${q.data.version}`}</span>
    </span>
  );
}

// AccountMenu is the account at the top bar's end: who is signed in and
// where its gateway answers, how the page looks, the settings and signing
// out.
export function AccountMenu() {
  const { theme } = useAppearance();
  const saveLook = useLookSave();
  const settings = useSettingsDialog();
  const session = useQuery({ queryKey: sessionKey, queryFn: getSession });
  const user = session.data?.user ?? "";
  const out = useMutation({
    mutationFn: signOut,
    onSettled: () => {
      queryClient.clear();
      queryClient.setQueryData(sessionKey, null);
    },
  });
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label={user ? `账号 ${user}` : "账号"}
        className="ml-1 grid size-7 cursor-pointer place-items-center rounded-full outline-none focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:size-11"
      >
        <Avatar name={user} className="size-7 text-xs transition-colors duration-150 hover:bg-pill" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-64 p-1">
        <div className="flex items-center gap-3 px-2.5 pt-2 pb-2.5">
          <Avatar name={user} className="size-9 text-sm" />
          <div className="flex min-w-0 flex-col">
            <span className="truncate text-sm font-semibold" title={user}>{user || "—"}</span>
            <GatewayLine />
          </div>
        </div>
        <DropdownMenuSeparator />
        <DropdownMenuSub>
          <DropdownMenuSubTrigger className="h-8 px-2.5">
            <span className="flex-1">外观</span>
            <span className="text-muted-foreground">{themes.find((t) => t.value === theme)?.label}</span>
          </DropdownMenuSubTrigger>
          <DropdownMenuSubContent className="w-36">
            <DropdownMenuRadioGroup value={theme} onValueChange={(t) => saveLook({ theme: t as Theme })}>
              {themes.map((t) => <DropdownMenuRadioItem key={t.value} value={t.value}>{t.label}</DropdownMenuRadioItem>)}
            </DropdownMenuRadioGroup>
          </DropdownMenuSubContent>
        </DropdownMenuSub>
        <DropdownMenuItem className="h-8 px-2.5" onSelect={() => settings.open()}>
          <span className="flex-1">设置</span>
          <span className="flex gap-1" aria-label={settingsKeys.join(" ")}>
            {settingsKeys.map((k) => <kbd key={k} className="grid h-5 min-w-5 place-items-center rounded-[5px] bg-pill px-1 font-sans text-2xs text-muted-foreground">{k}</kbd>)}
          </span>
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" className="h-8 px-2.5" onSelect={() => out.mutate()}>
          退出登录
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
