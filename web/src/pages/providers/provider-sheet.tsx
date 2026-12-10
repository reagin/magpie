import { useState, type FormEvent } from "react";
import { Plus, Trash2 } from "lucide-react";
import { addProviderKey, setProviderKey, type Provider } from "@/api/providers.api";
import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatAgo } from "@/utils/format";
import { useProviderChange } from "./use-providers";

function Section({ title, aside, children }: { title: string; aside?: React.ReactNode; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-2">
      <div className="flex items-center justify-between">
        <h3 className="text-xs font-medium text-muted-foreground">{title}</h3>
        {aside}
      </div>
      <div className="overflow-hidden rounded-lg border bg-card">{children}</div>
    </section>
  );
}

function Keys({ p }: { p: Provider }) {
  const [key, setKey] = useState("");
  const add = useProviderChange<string>("添加密钥失败", (k) => addProviderKey(p.id, k));
  const change = useProviderChange<{ action: "remove" | "on" | "off"; ref: string }>("修改密钥失败", ({ action, ref }) => setProviderKey(action, p.id, ref));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (key.trim() && !add.isPending) add.mutate(key.trim(), { onSuccess: () => setKey("") });
  };
  return (
    <Section title="密钥">
      {p.keyList.map((k) => (
        <div key={k.id} className="flex h-10 items-center gap-2 border-b border-hairline px-3 last:border-b-0">
          <StatusMark status={!k.on ? "off" : k.offUntil ? "warn" : "ok"} />
          <span className="min-w-0 flex-1 truncate font-mono text-xs">{k.masked}</span>
          {k.name && <span className="max-w-24 truncate text-xs text-muted-foreground">{k.name}</span>}
          <Switch size="sm" checked={k.on} aria-label="启用密钥" onCheckedChange={(on) => change.mutate({ action: on ? "on" : "off", ref: k.id })} />
          <Tooltip>
            <TooltipTrigger asChild>
              <Button variant="ghost" size="icon-xs" aria-label="移除密钥" onClick={() => change.mutate({ action: "remove", ref: k.id })}>
                <Trash2 />
              </Button>
            </TooltipTrigger>
            <TooltipContent>移除</TooltipContent>
          </Tooltip>
        </div>
      ))}
      <form onSubmit={submit} className="flex items-center gap-2 p-2">
        <Input className="h-7 font-mono text-xs sm:text-xs" placeholder="粘贴一个新密钥" value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" spellCheck={false} aria-label="新密钥" />
        <Button type="submit" variant="outline" size="sm"><Plus />添加</Button>
      </form>
    </Section>
  );
}

function Accounts({ p }: { p: Provider }) {
  const logins = p.account?.logins ?? [];
  return (
    <Section title={`${p.account?.agentName ?? ""} 账号`}>
      {logins.length === 0 && <p className="px-3 py-3 text-sm text-muted-foreground">没有已登录的账号</p>}
      {logins.map((l) => (
        <div key={l.user} className="flex h-10 items-center gap-2 border-b border-hairline px-3 last:border-b-0">
          <StatusMark status={!l.on ? "off" : l.lapsed ? "fail" : l.offUntil ? "warn" : "ok"} />
          <span className="min-w-0 flex-1 truncate select-text">{l.user}</span>
          {l.plan && <span className="text-xs text-muted-foreground">{l.plan}</span>}
          {l.active && <span className="text-xs text-primary">使用中</span>}
        </div>
      ))}
    </Section>
  );
}

function Models({ p }: { p: Provider }) {
  const models = p.models ?? [];
  return (
    <Section title="模型" aside={p.fetched && <span className="text-xs text-text-faint">{formatAgo(p.fetched)}更新</span>}>
      {p.listError && <p className="border-b border-hairline px-3 py-2 text-xs text-warning select-text">{p.listError}</p>}
      <div className="max-h-72 overflow-y-auto">
        {models.length === 0 && <p className="px-3 py-3 text-sm text-muted-foreground">没有模型</p>}
        {models.map((m) => (
          <div key={m.id} className="flex h-9 items-center gap-2 border-b border-hairline px-3 last:border-b-0">
            <StatusMark status={m.on ? "ok" : "off"} />
            <span className="min-w-0 flex-1 truncate font-mono text-xs select-text" title={m.id}>{m.id}</span>
            {m.name && m.name !== m.id && <span className="max-w-40 truncate text-xs text-muted-foreground" title={m.name}>{m.name}</span>}
          </div>
        ))}
      </div>
    </Section>
  );
}

// ProviderSheet is a provider's detail: its keys or accounts and models.
export function ProviderSheet({ provider: p, onOpenChange, onDelete }: { provider: Provider | null; onOpenChange: (o: boolean) => void; onDelete: (p: Provider) => void }) {
  return (
    <Sheet open={!!p} onOpenChange={onOpenChange}>
      <SheetContent className="flex w-full flex-col gap-0 sm:max-w-md">
        {p && (
          <>
            <SheetHeader className="border-b p-4">
              <SheetTitle className="flex items-center gap-2.5">
                <ProviderIcon name={p.icon} className="size-6" />
                <span className="truncate">{p.name || p.id}</span>
              </SheetTitle>
              <SheetDescription className="truncate font-mono text-xs">{p.host || p.chat || p.anthropic}</SheetDescription>
            </SheetHeader>
            <div className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto p-4">
              {p.account ? <Accounts p={p} /> : <Keys p={p} />}
              <Models p={p} />
            </div>
            <SheetFooter className="flex-row border-t p-3">
              <Button variant="ghost" className="mr-auto text-destructive hover:text-destructive" onClick={() => onDelete(p)}>
                <Trash2 />删除
              </Button>
              <Button variant="ghost" onClick={() => onOpenChange(false)}>关闭</Button>
            </SheetFooter>
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}
