import { useState, type FormEvent } from "react";
import { Trash2 } from "lucide-react";
import { addProviderKey, setProviderKey, type Provider } from "@/api/providers.api";
import { ListRow, MaskedKey, RowEditor, SectionLabel } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import type { Handle } from "@/components/sortable-list";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { formatAgo } from "@/utils/format";
import { useProviderChange } from "./use-providers";

// the row's second line: where its requests go and how many models it
// gives the agents, as magpie's own rows say it
function sub(p: Provider): string {
  const user = p.account?.logins?.find((l) => l.active)?.user;
  const where = user ?? p.host;
  if (p.off) return `${where} · 已关闭`;
  if (!p.ready) return `${where} · ${p.account ? "未登录" : "缺少密钥"}`;
  return `${where} · ${p.exposed ? `${p.exposed} 个模型` : "未暴露模型"}`;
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
    <div className="flex flex-col gap-1.5">
      <SectionLabel>API 密钥</SectionLabel>
      <div className="divide-y divide-hairline overflow-hidden rounded-lg border bg-card">
        {p.keyList.map((k) => (
          <div key={k.id} className="flex h-9 items-center gap-2.5 px-3">
            <MaskedKey masked={k.masked} on={k.on && !k.offUntil} />
            {k.name && <span className="max-w-32 truncate text-xs text-muted-foreground">{k.name}</span>}
            <span className="flex-1" />
            <Switch size="sm" checked={k.on} aria-label="启用密钥" onCheckedChange={(on) => change.mutate({ action: on ? "on" : "off", ref: k.id })} />
            <Button variant="destructive" size="icon-sm" aria-label="移除密钥" title="移除" onClick={() => change.mutate({ action: "remove", ref: k.id })}>
              <Trash2 />
            </Button>
          </div>
        ))}
        <form onSubmit={submit} className="flex items-center gap-2 px-3 py-2">
          <Input className="font-mono" placeholder="粘贴一个新密钥" value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" spellCheck={false} aria-label="新密钥" />
          <Button type="submit" variant="outline" size="action">添加</Button>
        </form>
      </div>
    </div>
  );
}

function Accounts({ p }: { p: Provider }) {
  const logins = p.account?.logins ?? [];
  return (
    <div className="flex flex-col gap-1.5">
      <SectionLabel>{p.account?.agentName} 账号</SectionLabel>
      <div className="divide-y divide-hairline overflow-hidden rounded-lg border bg-card">
        {logins.length === 0 && <p className="px-3 py-2.5 text-xs text-muted-foreground">没有已登录的账号</p>}
        {logins.map((l) => (
          <div key={l.user} className="flex h-9 items-center gap-2.5 px-3">
            <StatusMark status={!l.on ? "off" : l.lapsed ? "fail" : l.offUntil ? "warn" : "ok"} />
            <span className="min-w-0 flex-1 truncate select-text">{l.user}</span>
            {l.plan && <span className="text-xs text-muted-foreground">{l.plan}</span>}
            {l.active && <span className="text-xs text-foreground">使用中</span>}
          </div>
        ))}
      </div>
    </div>
  );
}

function Models({ p }: { p: Provider }) {
  const models = p.models ?? [];
  return (
    <div className="flex flex-col gap-1.5">
      <SectionLabel aside={p.fetched && <span className="text-2xs text-text-faint">{formatAgo(p.fetched)}更新</span>}>模型</SectionLabel>
      <div className="overflow-hidden rounded-lg border bg-card">
        {p.listError && <p className="border-b border-hairline px-3 py-2 text-xs text-warning select-text">{p.listError}</p>}
        <div className="max-h-64 divide-y divide-hairline overflow-y-auto">
          {models.length === 0 && <p className="px-3 py-2.5 text-xs text-muted-foreground">没有模型</p>}
          {models.map((m) => (
            <div key={m.id} className="flex h-8 items-center gap-2.5 px-3">
              <StatusMark status={m.on ? "ok" : "off"} />
              <span className="min-w-0 flex-1 truncate font-mono text-2xs select-text" title={m.id}>{m.id}</span>
              {m.name && m.name !== m.id && <span className="max-w-48 truncate text-xs text-muted-foreground" title={m.name}>{m.name}</span>}
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

type Props = {
  provider: Provider;
  handle?: Handle;
  open: boolean;
  onOpen: () => void;
  onToggle: (on: boolean) => void;
  onDelete: () => void;
};

// ProviderRow is a provider's row, and its editor in place under it while
// open: its keys or accounts and models.
export function ProviderRow({ provider: p, handle, open, onOpen, onToggle, onDelete }: Props) {
  const icon = <ProviderIcon name={p.icon} className="size-[22px]" />;
  const user = p.account?.logins?.find((l) => l.active)?.user;
  return (
    <div>
      <ListRow
        icon={handle ? handle(icon) : icon}
        name={p.name || p.id}
        sub={sub(p)}
        open={open}
        onOpen={onOpen}
        end={
          <>
            {p.key.set && !user ? <MaskedKey masked={p.key.masked} on={p.ready && !p.off} /> : <StatusMark status={p.off ? "off" : p.ready ? "ok" : "fail"} />}
            <Switch checked={!p.off} onCheckedChange={onToggle} aria-label={`使用 ${p.name}`} title={p.off ? "已关闭" : "已开启 · 关闭后不再向 Agent 提供其模型，密钥和设置保留"} />
          </>
        }
      />
      {open && (
        <RowEditor className="border-t border-hairline">
          {p.account ? <Accounts p={p} /> : <Keys p={p} />}
          <Models p={p} />
          <div className="flex justify-end">
            <Button variant="destructive" onClick={onDelete}><Trash2 />删除供应商</Button>
          </div>
        </RowEditor>
      )}
    </div>
  );
}
