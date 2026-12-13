import { useMemo, useState, type FormEvent } from "react";
import { KeyRound, MoreHorizontal, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { changeGatewayKey, type GatewayKey } from "@/api/caller-keys.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { CopyButton } from "@/components/copy-button";
import { List, ListRow, ListSkeleton } from "@/components/list";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useArrive } from "@/hooks/use-arrive";
import { useGatewayKeyChange, useGatewayKeys } from "@/hooks/use-gateway-keys";
import { useMoney } from "@/hooks/use-money";
import { formatInt, formatTokens } from "@/utils/format";
import { KeyEnd, KeysSummary, KeyTags, expired } from "./key-facts";
import { SecretDialog } from "./secret-dialog";

type SortKey = "order" | "name" | "today" | "month";

function value(k: GatewayKey, key: SortKey): string | number {
  switch (key) {
    case "name": return k.name.toLowerCase();
    case "today": return -(k.spend?.today.calls ?? 0);
    case "month": return -(k.spend?.month.cost ?? 0);
    default: return 0;
  }
}

function NameDialog({ open, title, initial, onClose, onSubmit }: { open: boolean; title: string; initial: string; onClose: () => void; onSubmit: (name: string) => void }) {
  const [name, setName] = useState(initial);
  // each opening starts from the name it is given; kept mounted, it folds away
  const [was, setWas] = useState(open);
  if (open !== was) {
    setWas(open);
    if (open) setName(initial);
  }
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

// KeysPage is the keys clients call the gateway and its MCP router with,
// one per client so usage is counted by key: their order and adding one
// in its bar, their figures at a glance, then each with what it may do,
// how much of its limit is used and its requests; renamed, rotated,
// turned off, put in order or removed here.
export function KeysPage() {
  const q = useGatewayKeys();
  const change = useGatewayKeyChange("修改网关密钥失败");
  const [sort, setSort] = useState<SortKey>("order");
  const [secret, setSecret] = useState<{ title: string; value: string } | null>(null);
  const [naming, setNaming] = useState<{ key?: GatewayKey } | null>(null);
  const [removing, setRemoving] = useState<GatewayKey | null>(null);

  const money = useMoney();
  const keys = q.data?.keys ?? [];
  const byID = useMemo(() => new Map(keys.map((k) => [k.id, k])), [keys]);
  const ids = useMemo(() => keys.map((k) => k.id), [keys]);
  const arrive = useArrive(q.isSuccess ? ids : null);
  const sorted = useMemo(() => (sort === "order" ? null : [...keys].sort((a, b) => { const x = value(a, sort), y = value(b, sort); return x < y ? -1 : x > y ? 1 : 0; })), [keys, sort]);

  const row = (k: GatewayKey, handle?: Handle) => {
    const icon = <span className="flex size-[18px] items-center justify-center text-muted-foreground"><KeyRound className="size-4" /></span>;
    return (
      <ListRow
        icon={handle ? handle(icon) : icon}
        name={<span className={k.off || expired(k) ? "text-muted-foreground" : ""}>{k.name || "未命名"}</span>}
        nameAside={<KeyTags k={k} />}
        sub={
          <span className="tabular-nums">
            <span className="font-mono">{k.masked}</span> · 今日 {formatInt(k.spend?.today.calls)} 次 · 本月 {money(k.spend?.month.cost)} · 共 {formatTokens(k.spend?.total.tokens)} token
          </span>
        }
        end={
          <>
            <KeyEnd k={k} />
            <CopyButton label="复制密钥" text={() => changeGatewayKey("copy-key", { key: k.id }).then((st) => st.secret)}>复制</CopyButton>
            <Switch checked={!k.off} aria-label={`启用 ${k.name}`} onCheckedChange={(on) => change.mutate({ action: on ? "on-key" : "off-key", key: k.id })} />
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label={`${k.name} 更多操作`}><MoreHorizontal /></Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setNaming({ key: k })}><Pencil className="size-4" />重命名</DropdownMenuItem>
                <DropdownMenuItem onSelect={() => change.mutate({ action: "rotate-key", key: k.id }, { onSuccess: (st) => st.secret && setSecret({ title: `${k.name} 的新密钥`, value: st.secret }) })}>
                  <RefreshCw className="size-4" />更换密钥
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" onSelect={() => setRemoving(k)}><Trash2 className="size-4" />删除</DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </>
        }
      />
    );
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4 *:shrink-0">
      <div className="flex min-h-8 items-center gap-2">
        {keys.length > 1 && (
          <Segmented<SortKey> size="sm" label="排序" className="max-sm:hidden" value={sort} onChange={setSort} items={[{ value: "order", label: "自定义" }, { value: "name", label: "名称" }, { value: "today", label: "今日调用" }, { value: "month", label: "本月花费" }]} />
        )}
        <span className="flex-1" />
        <Button variant="ghost" onClick={() => setNaming({})}><Plus />添加网关密钥</Button>
      </div>
      {keys.length > 0 && <KeysSummary keys={keys} />}
      {q.isPending ? (
        <ListSkeleton rows={2} />
      ) : q.isError ? (
        <RegionError title="读取网关密钥失败" error={q.error} />
      ) : keys.length === 0 ? (
        <List><RegionEmpty icon={KeyRound} title="还没有网关密钥" className="py-10" /></List>
      ) : sorted ? (
        <List>{sorted.map((k) => <div key={k.id}>{row(k)}</div>)}</List>
      ) : (
        <SortableList
          className="divide-y divide-hairline overflow-hidden rounded-card border bg-card"
          ids={ids}
          arrive={arrive}
          itemLabel={(id) => byID.get(id)?.name ?? id}
          onReorder={(_, m) => change.mutate({ action: "move-key", key: m.id, index: m.index })}
          renderItem={(id, handle) => {
            const k = byID.get(id);
            return k ? row(k, handle) : null;
          }}
        />
      )}
      <SecretDialog secret={secret?.value ?? null} title={secret?.title ?? ""} onClose={() => setSecret(null)} />
      <NameDialog
        open={!!naming}
        title={naming?.key ? "重命名网关密钥" : "添加网关密钥"}
        initial={naming?.key?.name ?? ""}
        onClose={() => setNaming(null)}
        onSubmit={(name) => {
          const k = naming?.key;
          if (k) change.mutate({ action: "rename-key", key: k.id, name }, { onSuccess: () => setNaming(null) });
          else change.mutate({ action: "add-key", name }, { onSuccess: (st) => { setNaming(null); if (st.secret) setSecret({ title: `已添加 ${name || "网关密钥"}`, value: st.secret }); } });
        }}
      />
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`删除 ${removing?.name ?? ""}？`}
        description="使用这个密钥的客户端将无法再调用网关，删除后不能恢复。"
        action="删除"
        onConfirm={() => { if (removing) change.mutate({ action: "remove-key", key: removing.id }); setRemoving(null); }}
      />
    </div>
  );
}
