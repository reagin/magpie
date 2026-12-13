import { useMemo, useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { KeyRound, MoreHorizontal, Pencil, Plus, RefreshCw, Search, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { changeGatewayKey, gatewayKeysKey, type GatewayKey } from "@/api/caller-keys.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { CopyButton } from "@/components/copy-button";
import { List, ListRow, ListSkeleton } from "@/components/list";
import { PickBar, PickRow } from "@/components/pick-bar";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useArrive } from "@/hooks/use-arrive";
import { useGatewayKeyChange, useGatewayKeys } from "@/hooks/use-gateway-keys";
import { useMoney } from "@/hooks/use-money";
import { usePicking } from "@/hooks/use-picking";
import { formatInt, formatTokens } from "@/utils/format";
import { runEach } from "@/utils/run-each";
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

function NameDialog({ open, title, note, initial, onClose, onSubmit }: { open: boolean; title: string; note: string; initial: string; onClose: () => void; onSubmit: (name: string) => void }) {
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
      <DialogContent className="sm:max-w-md">
        <form onSubmit={submit} className="contents">
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            <DialogDescription>{note}</DialogDescription>
          </DialogHeader>
          <div className="grid grid-cols-[88px_1fr] items-center gap-3 py-2">
            <Label htmlFor="key-name" className="text-muted-foreground">名称</Label>
            <Input id="key-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="例如：笔记本上的 Claude Code" autoFocus autoComplete="off" />
          </div>
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={onClose}>取消</Button>
            <Button type="submit">保存</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

const keyIcon = <span className="flex size-[18px] items-center justify-center text-muted-foreground"><KeyRound className="size-4" /></span>;

// KeysPage is the keys clients call the gateway and its MCP router with,
// one per client so usage is counted by key: adding one, their order,
// picking some to delete and finding one in its bar, their figures at a
// glance, then each with what it may do, how much of its limit is used
// and its requests; renamed, rotated, turned off, put in order or removed
// here.
export function KeysPage() {
  const q = useGatewayKeys();
  const change = useGatewayKeyChange("修改网关密钥失败");
  const [sort, setSort] = useState<SortKey>("order");
  const [secret, setSecret] = useState<{ title: string; value: string } | null>(null);
  const [naming, setNaming] = useState<{ key?: GatewayKey } | null>(null);
  const [removing, setRemoving] = useState<GatewayKey | null>(null);
  const [query, setQuery] = useState("");
  const [removingPicked, setRemovingPicked] = useState(false);
  const qc = useQueryClient();

  const money = useMoney();
  const keys = q.data?.keys ?? [];
  const byID = useMemo(() => new Map(keys.map((k) => [k.id, k])), [keys]);
  const ids = useMemo(() => keys.map((k) => k.id), [keys]);
  const arrive = useArrive(q.isSuccess ? ids : null);
  const sorted = useMemo(() => (sort === "order" ? null : [...keys].sort((a, b) => { const x = value(a, sort), y = value(b, sort); return x < y ? -1 : x > y ? 1 : 0; })), [keys, sort]);
  const needle = query.trim().toLowerCase();
  // the keys a search or a sort shows, in their order; null for the page's own
  const listed = needle ? (sorted ?? keys).filter((k) => `${k.name} ${k.masked}`.toLowerCase().includes(needle)) : sorted;
  const shown = (listed ?? keys).map((k) => k.id);
  // Select: the keys picked to delete together
  const { picked, pick, pickRow, start: startPicking, end: endPicking, keep } = usePicking(shown, removingPicked);
  const pickedList = picked ? keys.filter((k) => picked.has(k.id)) : [];
  const removePicked = async () => {
    const gone = pickedList;
    setRemovingPicked(false);
    const failed = await runEach(gone.map((k) => k.id), (id) => changeGatewayKey("remove-key", { key: id }));
    await qc.invalidateQueries({ queryKey: gatewayKeysKey });
    const removed = gone.length - failed.length;
    const ok = removed === 1 ? `已删除 ${gone.find((k) => !failed.some((f) => f.id === k.id))?.name}` : `已删除 ${removed} 个网关密钥`;
    if (!failed.length) {
      endPicking();
      toast.success(ok);
      return;
    }
    keep(failed.map((f) => f.id));
    const first = `${gone.find((k) => k.id === failed[0].id)?.name ?? failed[0].id} 未能删除：${failed[0].error}`;
    if (removed) toast.warning(ok, { description: first });
    else toast.error("删除网关密钥失败", { description: first });
  };

  const row = (k: GatewayKey, handle?: Handle) => {
    if (picked) return <PickRow icon={keyIcon} name={k.name || "未命名"} sub={<span className="font-mono">{k.masked}</span>} picked={picked.has(k.id)} onPick={(range) => pickRow(k.id, range)} />;
    const icon = keyIcon;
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
    <div className="flex min-h-0 flex-1 flex-col">
      {/* the figures first, once there are keys to count; then the bar
          and the list it works on. The page scrolls as one, the bar
          staying at its top while the list goes under it */}
      <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overscroll-contain px-4 pb-4 *:shrink-0">
        {keys.length > 0 && <KeysSummary keys={keys} />}
        <div className="@container/bar sticky top-0 z-10 -mb-3 flex min-h-7 items-center gap-1 bg-background pb-2">
          <div className="flex min-w-0 flex-1 items-center gap-1">
            {picked ? (
              <PickBar shown={shown} picked={picked} noun="网关密钥" action="删除" onPick={pick} onAct={() => setRemovingPicked(true)} onDone={endPicking} />
            ) : (
              <>
                <Button variant="ghost" onClick={() => setNaming({})}><Plus />添加网关密钥</Button>
                <span className="flex-1" />
                {keys.length > 1 && (
                  <Segmented<SortKey> size="sm" label="排序" className="mr-1 @max-2xl/bar:hidden" value={sort} onChange={setSort} items={[{ value: "order", label: "自定义" }, { value: "name", label: "名称" }, { value: "today", label: "今日调用" }, { value: "month", label: "本月花费" }]} />
                )}
                {keys.length > 0 && <Button variant="ghost" title="勾选网关密钥，一起删除" onClick={startPicking}>选择</Button>}
              </>
            )}
          </div>
          <Input className="w-[220px] max-sm:flex-1" placeholder="查找网关密钥" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="查找网关密钥" />
        </div>
        {q.isPending ? (
          <ListSkeleton rows={2} />
        ) : q.isError ? (
          <RegionError title="读取网关密钥失败" error={q.error} />
        ) : keys.length === 0 ? (
          <List><RegionEmpty icon={KeyRound} title="还没有网关密钥" className="py-10" /></List>
        ) : listed && !listed.length ? (
          <List><RegionEmpty icon={Search} title="没有匹配的网关密钥" className="py-10" /></List>
        ) : listed || picked ? (
          <List>{(listed ?? keys).map((k) => <div key={k.id}>{row(k)}</div>)}</List>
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
      </div>
      <SecretDialog secret={secret?.value ?? null} title={secret?.title ?? ""} onClose={() => setSecret(null)} />
      <NameDialog
        open={!!naming}
        title={naming?.key ? "重命名网关密钥" : "添加网关密钥"}
        note={naming?.key ? "名称只用来区分密钥，改名不影响在用的客户端。" : "每个客户端用一个密钥，用量按密钥分开统计。"}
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
      <ConfirmDialog
        open={removingPicked}
        onOpenChange={setRemovingPicked}
        title={pickedList.length === 1 ? `删除 ${pickedList[0].name}？` : `删除 ${pickedList.length} 个网关密钥？`}
        description={`使用${pickedList.length === 1 ? "这个" : "这些"}密钥的客户端将无法再调用网关，删除后不能恢复。\n${pickedList.map((k) => k.name || "未命名").join("、")}`}
        action="删除"
        onConfirm={removePicked}
      />
    </div>
  );
}
