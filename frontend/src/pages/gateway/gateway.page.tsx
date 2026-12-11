import { useMemo, useState, type FormEvent } from "react";
import { Check, Copy, KeyRound, MoreHorizontal, Pencil, Plus, RefreshCw, Server, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { changeGatewayKey, type GatewayKey } from "@/api/caller-keys.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { List, ListRow, SectionLabel } from "@/components/list";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useSettings } from "@/hooks/use-settings";
import { formatInt, formatMoney, formatTokens } from "@/utils/format";
import { SecretDialog } from "./secret-dialog";
import { useGatewayKeyChange, useGatewayKeys } from "./use-gateway-keys";

type SortKey = "order" | "name" | "today" | "month";

function value(k: GatewayKey, key: SortKey): string | number {
  switch (key) {
    case "name": return k.name.toLowerCase();
    case "today": return -(k.spend?.today.calls ?? 0);
    case "month": return -(k.spend?.month.cost ?? 0);
    default: return 0;
  }
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  return (
    <Button variant="ghost" size="icon-sm" aria-label={label} title={label} onClick={() => navigator.clipboard.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1200); })}>
      {done ? <Check className="text-success" /> : <Copy />}
    </Button>
  );
}

// the gateway's own card: that it runs, and where agents reach it
function GatewayCard() {
  const s = useSettings();
  const url = s.data?.gateway ?? "";
  return (
    <List>
      <div className="flex min-h-14 items-center gap-3 py-2.5 pr-3 pl-3.5">
        <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-pill text-text-secondary"><Server className="size-4" /></span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <span className="text-sm font-medium">网关</span>
            <span className={s.isError ? "text-xs text-destructive" : "text-xs text-success"}>{s.isError ? "无法连接" : "运行中"}</span>
          </div>
          <div className="mt-px truncate text-sub text-muted-foreground">{s.data ? `magpie ${s.data.version} · OpenAI、Anthropic、Gemini 兼容接口` : "—"}</div>
        </div>
      </div>
      <div className="flex min-h-10 items-center gap-2 px-3.5 py-1.5">
        <span className="w-12 shrink-0 text-xs text-muted-foreground">地址</span>
        <span className="min-w-0 flex-1 truncate font-mono text-xs select-text">{url ? `${url}/v1` : "—"}</span>
        {url && <CopyButton text={`${url}/v1`} label="复制地址" />}
      </div>
    </List>
  );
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

export function GatewayPage() {
  const q = useGatewayKeys();
  const change = useGatewayKeyChange("修改网关密钥失败");
  const [sort, setSort] = useState<SortKey>("order");
  const [secret, setSecret] = useState<{ title: string; value: string } | null>(null);
  const [naming, setNaming] = useState<{ key?: GatewayKey } | null>(null);
  const [removing, setRemoving] = useState<GatewayKey | null>(null);

  const keys = q.data?.keys ?? [];
  const byID = useMemo(() => new Map(keys.map((k) => [k.id, k])), [keys]);
  const ids = useMemo(() => keys.map((k) => k.id), [keys]);
  const sorted = useMemo(() => (sort === "order" ? null : [...keys].sort((a, b) => { const x = value(a, sort), y = value(b, sort); return x < y ? -1 : x > y ? 1 : 0; })), [keys, sort]);

  const copy = (k: GatewayKey) =>
    changeGatewayKey("copy-key", { key: k.id }).then(
      (st) => st.secret && navigator.clipboard.writeText(st.secret).then(() => toast.success(`已复制 ${k.name} 的密钥`)),
      (e: Error) => toast.error("复制密钥失败", { description: e.message }),
    );

  const row = (k: GatewayKey, handle?: Handle) => {
    const icon = <span className="flex size-[18px] items-center justify-center text-muted-foreground"><KeyRound className="size-4" /></span>;
    return (
      <ListRow
        icon={handle ? handle(icon) : icon}
        name={<span className={k.off ? "text-muted-foreground" : ""}>{k.name || "未命名"}</span>}
        sub={
          <span className="tabular-nums">
            <span className="font-mono">{k.masked}</span> · 今日 {formatInt(k.spend?.today.calls)} 次 · 本月 {formatMoney(k.spend?.month.cost)} · 共 {formatTokens(k.spend?.total.tokens)} 令牌
          </span>
        }
        end={
          <>
            <Button variant="ghost" onClick={() => copy(k)}><Copy />复制</Button>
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
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 pt-1 pb-4">
      <GatewayCard />
      <SectionLabel
        className="pt-3"
        aside={keys.length > 1 && (
          <Segmented<SortKey> size="sm" label="排序" value={sort} onChange={setSort} items={[{ value: "order", label: "自定义" }, { value: "name", label: "名称" }, { value: "today", label: "今日调用" }, { value: "month", label: "本月花费" }]} />
        )}
      >
        网关密钥
      </SectionLabel>
      {q.isPending ? (
        <RegionLoading />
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
          itemLabel={(id) => byID.get(id)?.name ?? id}
          onReorder={(_, m) => change.mutate({ action: "move-key", key: m.id, index: m.index })}
          renderItem={(id, handle) => {
            const k = byID.get(id);
            return k ? row(k, handle) : null;
          }}
        />
      )}
      <div><Button variant="ghost" onClick={() => setNaming({})}><Plus />添加网关密钥</Button></div>
      <SecretDialog secret={secret?.value ?? null} title={secret?.title ?? ""} onClose={() => setSecret(null)} />
      {naming && (
        <NameDialog
          open
          title={naming.key ? "重命名网关密钥" : "添加网关密钥"}
          initial={naming.key?.name ?? ""}
          onClose={() => setNaming(null)}
          onSubmit={(name) => {
            const k = naming.key;
            if (k) change.mutate({ action: "rename-key", key: k.id, name }, { onSuccess: () => setNaming(null) });
            else change.mutate({ action: "add-key", name }, { onSuccess: (st) => { setNaming(null); if (st.secret) setSecret({ title: `已添加 ${name || "网关密钥"}`, value: st.secret }); } });
          }}
        />
      )}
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
