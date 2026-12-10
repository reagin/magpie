import { useMemo, useState, type FormEvent } from "react";
import { ArrowDown, ArrowUp, Copy, KeyRound, MoreHorizontal, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { changeGatewayKey, type GatewayKey } from "@/api/caller-keys.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "cn";
import { formatInt, formatMoney, formatTokens } from "@/utils/format";
import { SecretDialog } from "./secret-dialog";
import { useGatewayKeyChange, useGatewayKeys } from "./use-gateway-keys";

type SortKey = "name" | "today" | "month" | "tokens";
type Sort = { key: SortKey; desc: boolean } | null;

const columns: { key: SortKey; label: string; className: string }[] = [
  { key: "name", label: "名称", className: "min-w-0 flex-1" },
  { key: "today", label: "今日调用", className: "w-20 text-right max-sm:hidden" },
  { key: "month", label: "本月花费", className: "w-24 text-right max-md:hidden" },
  { key: "tokens", label: "累计令牌", className: "w-24 text-right max-md:hidden" },
];

function value(k: GatewayKey, key: SortKey): string | number {
  switch (key) {
    case "name": return k.name.toLowerCase();
    case "today": return k.spend?.today.calls ?? 0;
    case "month": return k.spend?.month.cost ?? 0;
    case "tokens": return k.spend?.total.tokens ?? 0;
  }
}

function NameDialog({ open, title, initial, onClose, onSubmit }: { open: boolean; title: string; initial: string; onClose: () => void; onSubmit: (name: string) => void }) {
  const [name, setName] = useState(initial);
  const submit = (e: FormEvent) => { e.preventDefault(); onSubmit(name.trim()); };
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-sm">
        <form onSubmit={submit} className="contents">
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            <DialogDescription className="sr-only">网关密钥的名称</DialogDescription>
          </DialogHeader>
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="例如：笔记本上的 Claude Code" autoFocus aria-label="名称" />
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={onClose}>取消</Button>
            <Button type="submit">保存</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function KeysPage() {
  const q = useGatewayKeys();
  const change = useGatewayKeyChange("修改网关密钥失败");
  const [sort, setSort] = useState<Sort>(null);
  const [secret, setSecret] = useState<{ title: string; value: string } | null>(null);
  const [naming, setNaming] = useState<{ key?: GatewayKey } | null>(null);
  const [removing, setRemoving] = useState<GatewayKey | null>(null);

  const keys = q.data?.keys ?? [];
  const byID = useMemo(() => new Map(keys.map((k) => [k.id, k])), [keys]);
  const ids = useMemo(() => keys.map((k) => k.id), [keys]);
  const sorted = useMemo(() => {
    if (!sort) return null;
    return [...keys].sort((a, b) => {
      const x = value(a, sort.key), y = value(b, sort.key);
      const c = x < y ? -1 : x > y ? 1 : 0;
      return sort.desc ? -c : c;
    });
  }, [keys, sort]);

  // a column's header sorts by it, then the other way, then back to the
  // order the keys are kept in, which dragging sets
  const cycle = (key: SortKey) => setSort((s) => (s?.key !== key ? { key, desc: key !== "name" } : s.desc === (key !== "name") ? { key, desc: !s.desc } : null));

  const copy = (k: GatewayKey) =>
    changeGatewayKey("copy-key", { key: k.id }).then(
      (st) => st.secret && navigator.clipboard.writeText(st.secret).then(() => toast.success(`已复制 ${k.name} 的密钥`)),
      (e: Error) => toast.error("复制密钥失败", { description: e.message }),
    );

  const row = (k: GatewayKey, grip?: React.ReactNode) => (
    <div className="flex h-11 items-center gap-3 bg-card px-3">
      {grip}
      <div className="flex min-w-0 flex-1 items-center gap-3">
        <span className={cn("min-w-0 truncate text-base font-medium sm:w-48 sm:flex-none", k.off && "text-muted-foreground")}>{k.name || "未命名"}</span>
        <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground max-sm:hidden">{k.masked}</span>
      </div>
      <span className="w-20 shrink-0 text-right text-xs tabular-nums max-sm:hidden">{formatInt(k.spend?.today.calls)}</span>
      <span className="w-24 shrink-0 text-right text-xs tabular-nums max-md:hidden">{formatMoney(k.spend?.month.cost)}</span>
      <span className="w-24 shrink-0 text-right text-xs tabular-nums max-md:hidden">{formatTokens(k.spend?.total.tokens)}</span>
      <span className="flex shrink-0 items-center gap-1">
        <Tooltip>
          <TooltipTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label={`复制 ${k.name} 的密钥`} onClick={() => copy(k)}><Copy /></Button>
          </TooltipTrigger>
          <TooltipContent>复制密钥</TooltipContent>
        </Tooltip>
        <Switch checked={!k.off} aria-label={`${k.name} 启用`} onCheckedChange={(on) => change.mutate({ action: on ? "on-key" : "off-key", key: k.id })} />
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label={`${k.name} 更多操作`}><MoreHorizontal /></Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem onSelect={() => setNaming({ key: k })}><Pencil className="size-4" />重命名</DropdownMenuItem>
            <DropdownMenuItem
              onSelect={() =>
                change.mutate({ action: "rotate-key", key: k.id }, { onSuccess: (st) => st.secret && setSecret({ title: `${k.name} 的新密钥`, value: st.secret }) })
              }
            >
              <RefreshCw className="size-4" />更换密钥
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={() => setRemoving(k)}><Trash2 className="size-4" />删除</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </span>
    </div>
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 px-3 pb-4 sm:px-4">
      <div className="flex min-h-8 shrink-0 items-center gap-2">
        <div className="flex-1" />
        <Button onClick={() => setNaming({})}><Plus /><span className="max-sm:sr-only">添加网关密钥</span></Button>
      </div>
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border bg-card">
        {q.isPending ? (
          <RegionLoading />
        ) : q.isError ? (
          <RegionError title="读取网关密钥失败" error={q.error} />
        ) : keys.length === 0 ? (
          <RegionEmpty icon={KeyRound} title="还没有网关密钥" />
        ) : (
          <>
            <div className="flex h-9 shrink-0 items-center gap-3 border-b bg-surface-2 px-3 text-xs text-text-secondary" role="row">
              {!sorted && <span className="w-5 shrink-0" />}
              {columns.map((c) => (
                <button key={c.key} type="button" onClick={() => cycle(c.key)} className={cn("flex cursor-pointer items-center gap-1 outline-none hover:text-foreground focus-visible:underline", c.className, c.key !== "name" && "justify-end")} aria-sort={sort?.key === c.key ? (sort.desc ? "descending" : "ascending") : "none"}>
                  {c.label}
                  {sort?.key === c.key && (sort.desc ? <ArrowDown className="size-3" /> : <ArrowUp className="size-3" />)}
                </button>
              ))}
              <span className="w-[100px] shrink-0" />
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto">
              {sorted ? (
                <div className="divide-y divide-hairline">{sorted.map((k) => <div key={k.id}>{row(k)}</div>)}</div>
              ) : (
                <SortableList
                  className="divide-y divide-hairline"
                  ids={ids}
                  itemLabel={(id) => byID.get(id)?.name ?? id}
                  onReorder={(_, m) => change.mutate({ action: "move-key", key: m.id, index: m.index })}
                  renderItem={(id, grip) => {
                    const k = byID.get(id);
                    return k ? row(k, grip) : null;
                  }}
                />
              )}
            </div>
          </>
        )}
      </div>
      <SecretDialog secret={secret?.value ?? null} title={secret?.title ?? ""} onClose={() => setSecret(null)} />
      {naming && (
        <NameDialog
          open
          title={naming.key ? "重命名网关密钥" : "添加网关密钥"}
          initial={naming.key?.name ?? ""}
          onClose={() => setNaming(null)}
          onSubmit={(name) => {
            const k = naming.key;
            if (k) {
              change.mutate({ action: "rename-key", key: k.id, name }, { onSuccess: () => setNaming(null) });
            } else {
              change.mutate({ action: "add-key", name }, { onSuccess: (st) => { setNaming(null); if (st.secret) setSecret({ title: `已添加 ${name || "网关密钥"}`, value: st.secret }); } });
            }
          }}
        />
      )}
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`删除 ${removing?.name ?? ""}？`}
        description="使用这个密钥的客户端将无法再调用网关，删除后不能恢复。"
        action="删除"
        onConfirm={() => {
          if (removing) change.mutate({ action: "remove-key", key: removing.id });
          setRemoving(null);
        }}
      />
    </div>
  );
}
