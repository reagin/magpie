import { useMemo, useState } from "react";
import { Boxes, Plus, Search } from "lucide-react";
import { toast } from "sonner";
import { arrangeProviders, deleteProvider, setProviderOn, type Provider } from "@/api/providers.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { AddProviderDialog } from "./add-provider-dialog";
import { ProviderRow } from "./provider-row";
import { ProviderSheet } from "./provider-sheet";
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

  const row = (p: Provider, grip?: React.ReactNode) => (
    <ProviderRow
      provider={p}
      grip={grip}
      onOpen={() => setOpenID(p.id)}
      onToggle={(on) => toggle.mutate({ id: p.id, on })}
      onDelete={() => setRemoving(p)}
    />
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 px-3 pb-4 sm:px-4">
      <div className="flex min-h-8 shrink-0 items-center gap-2">
        <div className="relative max-w-xs flex-1">
          <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-text-faint" />
          <Input className="pl-8" placeholder="搜索供应商" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="搜索供应商" />
        </div>
        <div className="flex-1" />
        <Button onClick={() => setAdding(true)}><Plus /><span className="max-sm:sr-only">添加供应商</span></Button>
      </div>
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border bg-card">
        {q.isPending ? (
          <RegionLoading />
        ) : q.isError ? (
          <RegionError title="读取供应商失败" error={q.error} />
        ) : providers.length === 0 ? (
          <RegionEmpty icon={Boxes} title="还没有供应商" />
        ) : (
          <div className="min-h-0 flex-1 overflow-y-auto">
            {filtered ? (
              filtered.length ? (
                <div className="divide-y divide-hairline">{filtered.map((p) => <div key={p.id}>{row(p)}</div>)}</div>
              ) : (
                <RegionEmpty icon={Search} title="没有匹配的供应商" />
              )
            ) : (
              <SortableList
                className="divide-y divide-hairline"
                ids={ids}
                itemLabel={(id) => byID.get(id)?.name ?? id}
                onReorder={(order) => arrange.mutate(order)}
                renderItem={(id, grip) => {
                  const p = byID.get(id);
                  return p ? row(p, grip) : null;
                }}
              />
            )}
          </div>
        )}
      </div>
      <AddProviderDialog open={adding} onOpenChange={setAdding} presets={q.data?.presets ?? []} />
      <ProviderSheet provider={openID ? (byID.get(openID) ?? null) : null} onOpenChange={(o) => !o && setOpenID(null)} onDelete={(p) => setRemoving(p)} />
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`删除 ${removing?.name ?? ""}？`}
        description="它的密钥、账号与模型设置会一并移除，路由组里引用它的成员将不再可用。"
        action="删除"
        onConfirm={() => {
          if (!removing) return;
          const p = removing;
          remove.mutate(p.id, {
            onSuccess: () => {
              toast.success(`已删除 ${p.name}`);
              setOpenID(null);
            },
          });
          setRemoving(null);
        }}
      />
    </div>
  );
}
