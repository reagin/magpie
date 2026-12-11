import { useState, type KeyboardEvent } from "react";
import { Check, Copy, Pencil, Plus } from "lucide-react";
import { toast } from "sonner";
import { post } from "@/api/client";
import type { Provider, ProvidersState } from "@/api/providers.api";
import { cn } from "cn";
import { useProviderChange } from "../use-providers";
import { EdInput, TextButton } from "./parts";

type Key = Provider["keyList"][number];

const keyShown = (k: Key) => k.name || k.masked;

// an in-place box for a key's name or its new value: Enter saves, Escape leaves
function InPlace({ value, placeholder, secret, onSave, onDone }: { value: string; placeholder: string; secret?: boolean; onSave: (v: string) => void; onDone: () => void }) {
  const [v, setV] = useState(value);
  const keys = (e: KeyboardEvent) => {
    e.stopPropagation();
    if (e.key === "Enter") { e.preventDefault(); onSave(v.trim()); onDone(); }
    if (e.key === "Escape") { e.preventDefault(); onDone(); }
  };
  return <EdInput autoFocus type={secret ? "password" : "text"} className={cn("h-6 max-w-[260px] flex-1", secret && "font-mono")} value={v} placeholder={placeholder} onChange={(e) => setV(e.target.value)} onKeyDown={keys} onBlur={onDone} />;
}

const row = "group/acc flex min-h-[38px] items-center gap-[9px] py-[5px] pr-2 pl-[11px] text-[12.5px] [&+&]:border-t [&+&]:border-hairline";
const iconBtn = "inline-flex size-[22px] shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground outline-none hover:bg-foreground/[.06] hover:text-foreground focus-visible:bg-foreground/[.06]";
// a row's Switch off and Remove show while the row is pointed at
const quiet = "opacity-0 group-hover/acc:opacity-100 focus-visible:opacity-100";
const using = "rounded-full px-2 py-0.5 text-[11px] whitespace-nowrap text-text-secondary ring-1 ring-border ring-inset";

// AddKey is the row that adds a key: its name, the key, and Add
function AddKey({ p, onDone }: { p: Provider; onDone: () => void }) {
  const [name, setName] = useState("");
  const [key, setKey] = useState("");
  const add = useProviderChange<void>("添加密钥失败", () => post<ProvidersState>("keys/add", { id: p.id, name, key }));
  const go = () => !add.isPending && add.mutate(undefined, { onSuccess: () => { toast.success("已添加密钥，前面的密钥用完时由它接上"); onDone(); } });
  const keys = (e: KeyboardEvent) => {
    e.stopPropagation();
    if (e.key === "Enter") { e.preventDefault(); go(); }
    if (e.key === "Escape") { e.preventDefault(); onDone(); }
  };
  return (
    <div className="flex flex-col gap-2 border-t border-hairline bg-surface-2 px-[11px] py-2.5">
      <div className="flex gap-1.5">
        <EdInput className="w-[38%] flex-none" value={name} placeholder="名称（可选），例如 团队" onChange={(e) => setName(e.target.value)} onKeyDown={keys} />
        <EdInput autoFocus type="password" className="font-mono" value={key} placeholder="粘贴 API 密钥" onChange={(e) => setKey(e.target.value)} onKeyDown={keys} />
      </div>
      <div className="flex items-center gap-1">
        {p.keysUrl && <a href={p.keysUrl} target="_blank" rel="noreferrer" className="text-xs text-primary hover:underline">获取密钥 ↗</a>}
        <span className="flex-1" />
        <TextButton onClick={onDone}>取消</TextButton>
        <TextButton tone="primary" aria-busy={add.isPending || undefined} onClick={go}>{add.isPending ? "添加中…" : "添加"}</TextButton>
      </div>
    </div>
  );
}

// KeysField is a key provider's keys, one row each as an account is: the
// dot ticks it in use, the first ticked one is asked first
export function KeysField({ p }: { p: Provider }) {
  const act = useProviderChange<{ path: string; body: Record<string, unknown> }>("修改密钥失败", ({ path, body }) => post<ProvidersState>(path, body));
  const run = (path: string, body: Record<string, unknown>, ok?: string) => act.mutate({ path, body: { id: p.id, ...body } }, { onSuccess: () => ok && toast.success(ok) });
  const [renaming, setRenaming] = useState<string | null>(null);
  const [replacing, setReplacing] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [copied, setCopied] = useState<string | null>(null);
  const several = p.keyList.filter((k) => k.on).length > 1;

  const copy = async (k: Key) => {
    try {
      const r = await post<{ key: string }>("provider/key", { id: p.id, account: k.id });
      await navigator.clipboard.writeText(r.key);
      setCopied(k.id);
      setTimeout(() => setCopied((c) => (c === k.id ? null : c)), 1200);
    } catch (e) {
      toast.error("复制密钥失败", { description: e instanceof Error ? e.message : String(e) });
    }
  };

  return (
    <div className="flex flex-col overflow-hidden rounded-[10px] border bg-card">
      {p.keyList.map((k) => (
        <div key={k.id} className={row} onDoubleClick={(e) => !(e.target as HTMLElement).closest("button, input") && setReplacing(k.id)}>
          <button
            type="button"
            title={k.on ? "停用这个密钥" : "同时启用这个密钥"}
            aria-label={k.on ? "停用这个密钥" : "同时启用这个密钥"}
            aria-pressed={k.on}
            onClick={() => run(k.on ? "keys/off" : "keys/on", { ref: k.id })}
            className={cn("inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-full outline-none focus-visible:ring-2 focus-visible:ring-primary", k.on ? "bg-foreground text-card" : "text-muted-foreground ring-[1.5px] ring-text-faint ring-inset")}
          >
            {k.on && <Check className="size-2.5" strokeWidth={3} />}
          </button>
          {renaming === k.id ? (
            <InPlace value={k.name ?? ""} placeholder="名称，例如 个人 或 团队" onSave={(n) => run("keys/rename", { ref: k.id, name: n })} onDone={() => setRenaming(null)} />
          ) : replacing === k.id ? (
            <InPlace secret value="" placeholder={`粘贴 ${keyShown(k)} 的新值`} onSave={(v) => v && run("keys/replace", { ref: k.id, key: v }, "密钥已更换")} onDone={() => setReplacing(null)} />
          ) : (
            <>
              <button type="button" title="重命名" onClick={() => setRenaming(k.id)} className={cn("min-w-0 cursor-pointer truncate rounded-sm text-left font-medium outline-none hover:underline focus-visible:underline", !k.on && "text-muted-foreground", !k.name && "font-mono text-[11.5px]")}>
                {keyShown(k)}
              </button>
              {k.name && <span className="rounded-[5px] bg-pill px-1.5 py-px font-mono text-[11px] whitespace-nowrap text-muted-foreground">{k.masked}</span>}
              <button type="button" title="复制" aria-label="复制" className={iconBtn} onClick={() => copy(k)}>
                {copied === k.id ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
              </button>
              <button type="button" title="为这个密钥粘贴新的值，名称、顺序和设置保持不变" aria-label="更换密钥" className={iconBtn} onClick={() => setReplacing(k.id)}>
                <Pencil className="size-3" />
              </button>
            </>
          )}
          {k.offUntil && <span className={using}>{new Date(k.offUntil).toLocaleString("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" })} 恢复使用</span>}
          <span className="flex-1" />
          <span className="flex shrink-0 items-center gap-0.5">
            {(!k.on || several) && (
              <TextButton className={cn(k.on && quiet)} title={k.on ? "停用这个密钥" : "同时启用这个密钥"} onClick={() => run(k.on ? "keys/off" : "keys/on", { ref: k.id })}>
                {k.on ? "停用" : "启用"}
              </TextButton>
            )}
            {(!k.active || several) && <TextButton className={quiet} onClick={() => run("keys/remove", { ref: k.id }, "已移除密钥")}>移除</TextButton>}
            {k.active ? (
              <span className={using}>{several ? "首选" : "使用中"}</span>
            ) : k.on ? (
              <TextButton onClick={() => run("keys/use", { ref: k.id }, `${p.name} 会先用 ${keyShown(k)}`)}>设为首选</TextButton>
            ) : null}
          </span>
        </div>
      ))}
      {adding ? (
        <AddKey p={p} onDone={() => setAdding(false)} />
      ) : (
        <button type="button" onClick={() => setAdding(true)} className={cn(row, "group/add w-full cursor-pointer text-left text-text-secondary outline-none hover:bg-surface-2 hover:text-foreground focus-visible:bg-surface-2")}>
          <span className="inline-flex size-4 shrink-0 items-center justify-center rounded-full ring-[1.5px] ring-text-faint ring-inset group-hover/add:ring-foreground">
            <Plus className="size-2.5" strokeWidth={2.4} />
          </span>
          <span>添加另一个密钥</span>
        </button>
      )}
    </div>
  );
}
