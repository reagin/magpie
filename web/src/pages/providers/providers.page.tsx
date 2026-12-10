import { useMemo, useState } from "react";
import { Boxes, Plus, Search } from "lucide-react";
import { toast } from "sonner";
import { arrangeProviders, deleteProvider, setProviderOn, type Provider } from "@/api/providers.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { List } from "@/components/list";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { AddPanel } from "./add-panel";
import { ProviderRow } from "./provider-row";
import { useProviderChange, useProviders } from "./use-providers";

export function ProvidersPage() {
  const q = useProviders();
  const [query, setQuery] = useState("");
  const [adding, setAdding] = useState(false);
  const [openID, setOpenID] = useState<string | null>(null);
  const [removing, setRemoving] = useState<Provider | null>(null);

  const arrange = useProviderChange<string[]>("调整顺序失败", arrangeProviders);
  const toggle = useProviderChange<{ id: string; on: boolean }>("切换供应商失败", ({ id, on }) => setProviderOn(id, on));
  const remove = useProviderChange<string>("删除供应商失败", deleteProvider);

  const providers = q.data?.providers ?? [];
  const byID = useMemo(() => new Map(providers.map((p) => [p.id, p])), [providers]);
  const ids = useMemo(() => providers.map((p) => p.id), [providers]);
  const needle = query.trim().toLowerCase();
  const filtered = needle ? providers.filter((p) => `${p.name} ${p.id} ${p.host}`.toLowerCase().includes(needle)) : null;

  const row = (p: Provider, handle?: Handle) => (
    <ProviderRow
      provider={p}
      handle={handle}
      open={openID === p.id}
      onOpen={() => setOpenID((o) => (o === p.id ? null : p.id))}
      onToggle={(on) => toggle.mutate({ id: p.id, on })}
      onDelete={() => setRemoving(p)}
    />
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 pb-4">
      <div className="flex min-h-7 shrink-0 items-center justify-end gap-1">
        {!adding && <Input className="w-[220px] max-sm:flex-1" placeholder="查找供应商" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="查找供应商" />}
      </div>
      {q.isPending ? (
        <RegionLoading />
      ) : q.isError ? (
        <RegionError title="读取供应商失败" error={q.error} />
      ) : (
        <>
          {providers.length === 0 ? (
            <List><RegionEmpty icon={Boxes} title="还没有供应商" className="py-10" /></List>
          ) : filtered ? (
            filtered.length ? <List>{filtered.map((p) => <div key={p.id}>{row(p)}</div>)}</List> : <List><RegionEmpty icon={Search} title="没有匹配的供应商" className="py-10" /></List>
          ) : (
            <SortableList
              className="divide-y divide-hairline overflow-hidden rounded-card border bg-card"
              ids={ids}
              itemLabel={(id) => byID.get(id)?.name ?? id}
              onReorder={(order) => arrange.mutate(order)}
              renderItem={(id, handle) => {
                const p = byID.get(id);
                return p ? row(p, handle) : null;
              }}
            />
          )}
          {adding ? (
            <div className="pt-2"><AddPanel presets={q.data?.presets ?? []} onClose={() => setAdding(false)} /></div>
          ) : (
            <div><Button variant="ghost" onClick={() => setAdding(true)}><Plus />添加供应商</Button></div>
          )}
        </>
      )}
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`删除 ${removing?.name ?? ""}？`}
        description="它的密钥、账号与模型设置会一并移除，路由组里引用它的成员将不再可用。"
        action="删除"
        onConfirm={() => {
          if (!removing) return;
          const p = removing;
          remove.mutate(p.id, { onSuccess: () => { toast.success(`已删除 ${p.name}`); setOpenID(null); } });
          setRemoving(null);
        }}
      />
    </div>
  );
}
