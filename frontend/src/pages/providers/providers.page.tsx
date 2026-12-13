import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, Boxes, Plus, Search } from "lucide-react";
import { Navigate, useNavigate, useParams } from "react-router";
import { toast } from "sonner";
import { cn } from "cn";
import { arrangeProviders, deleteProvider, deleteProviders, setProviderOn, type Provider } from "@/api/providers.api";
import { getAllowances, getUsage } from "@/api/usage.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { List, ListSkeleton } from "@/components/list";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useArrive } from "@/hooks/use-arrive";
import { AddPanel } from "./add-panel";
import { ProviderEditor, blankProvider, type EditorProvider } from "./editor";
import { PickBar, PickRow } from "./pick-bar";
import { ProviderRow } from "./provider-row";
import { ProvidersSummary } from "./providers-summary";
import { useProviderChange, useProviders } from "./use-providers";

// ProvidersPage shows either the providers added, or, at /providers/add,
// those to add from; its toolbar follows the view shown
export function ProvidersPage() {
  const q = useProviders();
  const { view } = useParams();
  const navigate = useNavigate();
  const adding = view === "add";
  const [query, setQuery] = useState("");
  // what the view to add from is searched for
  const [find, setFind] = useState("");
  // editing: a provider's editor, a copy of it (Duplicate), or a new custom one
  const [editing, setEditing] = useState<{ id: string; mode?: "copy" | "new" } | null>(null);
  const [removing, setRemoving] = useState<Provider | null>(null);
  // Select: the providers picked to remove together, null while not picking
  const [picked, setPicked] = useState<Set<string> | null>(null);
  const [lastPick, setLastPick] = useState<string | null>(null);
  const [removingPicked, setRemovingPicked] = useState(false);

  const arrange = useProviderChange<string[]>("调整顺序失败", arrangeProviders);
  const toggle = useProviderChange<{ id: string; on: boolean }>("切换供应商失败", ({ id, on }) => setProviderOn(id, on));
  const remove = useProviderChange<string>("移除供应商失败", deleteProvider);
  const removeAll = useProviderChange("移除供应商失败", deleteProviders);

  const providers = q.data?.providers ?? [];
  // what each served today, and what its accounts have left
  const usage = useQuery({ queryKey: ["usage", "summary", "today"], queryFn: ({ signal }) => getUsage("today", signal), refetchInterval: 30_000 });
  const allowances = useQuery({ queryKey: ["usage", "allowances"], queryFn: ({ signal }) => getAllowances(signal), refetchInterval: 60_000 });
  const todayOf = useMemo(() => new Map((usage.data?.providers ?? []).map((s) => [s.id, s])), [usage.data]);
  const allowanceOf = (id: string) => (allowances.data ?? []).filter((a) => a.provider === id);
  const byID = useMemo(() => new Map(providers.map((p) => [p.id, p])), [providers]);
  const ids = useMemo(() => providers.map((p) => p.id), [providers]);
  const arrive = useArrive(q.isSuccess ? ids : null);
  const needle = query.trim().toLowerCase();
  const filtered = needle ? providers.filter((p) => `${p.name} ${p.id} ${p.host}`.toLowerCase().includes(needle)) : null;

  // the rows shown, in the page's order: a search hides some
  const shown = (filtered ?? providers).map((p) => p.id);
  const pick = (ids: string[], on: boolean) => setPicked((s) => {
    const next = new Set(s);
    for (const id of ids) if (on) next.add(id); else next.delete(id);
    return next;
  });
  const pickRow = (id: string, range: boolean) => {
    if (!picked) return;
    const on = !picked.has(id);
    const i = shown.indexOf(id), j = range && lastPick ? shown.indexOf(lastPick) : -1;
    pick(i >= 0 && j >= 0 ? shown.slice(Math.min(i, j), Math.max(i, j) + 1) : [id], on);
    setLastPick(id);
  };
  const endPicking = () => { setPicked(null); setLastPick(null); };
  // a provider gone is no longer picked; Escape ends picking
  useEffect(() => {
    if (!picked) return;
    const end = (e: KeyboardEvent) => { if (e.key === "Escape" && !e.defaultPrevented && !removingPicked) { e.preventDefault(); endPicking(); } };
    addEventListener("keydown", end);
    return () => removeEventListener("keydown", end);
  }, [picked, removingPicked]);
  const pickedList = picked ? providers.filter((p) => picked.has(p.id)) : [];

  const openAdding = () => {
    endPicking();
    setFind("");
    navigate("/providers/add");
  };
  // back to the providers added, where the one just added shows
  const back = () => navigate("/providers", { replace: true });
  if (view && !adding) return <Navigate to="/providers" replace />;

  const row = (p: Provider, handle?: Handle) => picked ? (
    <PickRow p={p} picked={picked.has(p.id)} onPick={(range) => pickRow(p.id, range)} />
  ) : (
    <ProviderRow
      provider={p}
      handle={handle}
      onOpen={() => setEditing({ id: p.id })}
      onToggle={(on) => toggle.mutate({ id: p.id, on })}
      today={todayOf.get(p.id)}
      allowances={allowanceOf(p.id)}
    />
  );

  // the list's card: the region's whole height, its rows scrolling inside
  const fill = "min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain";
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-h-7 shrink-0 items-center gap-1 px-4 pb-2">
        {adding ? (
          <>
            <Tooltip>
              <TooltipTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label="返回已添加的供应商" onClick={back}><ArrowLeft /></Button>
              </TooltipTrigger>
              <TooltipContent>返回已添加的供应商</TooltipContent>
            </Tooltip>
            {/* the search at the row's end, as on the list; actions before it */}
            <span className="flex-1 max-sm:hidden" />
            <Button variant="ghost" onClick={() => setEditing({ id: "", mode: "new" })}><Plus />自定义供应商</Button>
            <Input key="find" autoFocus className="w-[220px] max-sm:flex-1" placeholder="查找要添加的供应商" value={find} onChange={(e) => setFind(e.target.value)} aria-label="查找要添加的供应商" />
          </>
        ) : (
          <>
            {/* picking changes this row in place: Done where Select was and
                the search where it was, the two halves of a phone's row */}
            <div className="flex min-w-0 flex-1 items-center gap-1">
              {picked ? (
                <PickBar shown={shown} picked={picked} onPick={pick} onRemove={() => setRemovingPicked(true)} onDone={endPicking} />
              ) : (
                <>
                  <Button variant="ghost" onClick={openAdding}><Plus />添加供应商</Button>
                  <span className="flex-1" />
                  {providers.length > 0 && (
                    <Button variant="ghost" title="勾选供应商，一起移除" onClick={() => setPicked(new Set())}>选择</Button>
                  )}
                </>
              )}
            </div>
            <Input key="query" className="w-[220px] max-sm:flex-1" placeholder="查找供应商" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="查找供应商" />
          </>
        )}
      </div>
      {/* the list's card fills the view under the toolbar whatever it holds,
          its rows scrolling inside it; the catalog scrolls the region */}
      <div className={cn("flex min-h-0 flex-1 flex-col gap-3 px-4 pb-4", (adding || !q.isSuccess) && "gap-2 overflow-y-auto overscroll-contain")}>
        {!adding && q.isSuccess && providers.length > 0 && <ProvidersSummary providers={providers} usage={usage.data} allowances={allowances.data ?? []} />}
        {q.isPending ? (
          <ListSkeleton className={fill} />
        ) : q.isError ? (
          <RegionError title="读取供应商失败" error={q.error} />
        ) : adding ? (
          <AddPanel state={q.data} query={find} onOpen={(id) => setEditing({ id })} onAdded={back} />
        ) : providers.length === 0 ? (
          <List className={cn(fill, "flex flex-col justify-center")}><RegionEmpty icon={Boxes} title="还没有供应商" /></List>
        ) : filtered && !filtered.length ? (
          <List className={cn(fill, "flex flex-col justify-center")}><RegionEmpty icon={Search} title="没有匹配的供应商" /></List>
        ) : filtered || picked ? (
          <List className={fill}>{(filtered ?? providers).map((p) => <div key={p.id}>{row(p)}</div>)}</List>
        ) : (
          <SortableList
            className={cn("divide-y divide-hairline rounded-card border bg-card", fill)}
            ids={ids}
            arrive={arrive}
            itemLabel={(id) => byID.get(id)?.name ?? id}
            onReorder={(order) => arrange.mutate(order)}
            renderItem={(id, handle) => {
              const p = byID.get(id);
              return p ? row(p, handle) : null;
            }}
          />
        )}
      </div>
      <ProviderEditor
        editing={editing?.mode === "new" ? { p: blankProvider, mode: "new" } : editing && byID.has(editing.id) ? { p: byID.get(editing.id) as EditorProvider, mode: editing.mode } : null}
        all={providers}
        onClose={() => setEditing(null)}
        onRemove={(p) => setRemoving(p)}
        onDuplicate={(p) => setEditing({ id: p.id, mode: "copy" })}
        onAdded={() => adding && back()}
      />
      <ConfirmDialog
        open={removingPicked}
        onOpenChange={setRemovingPicked}
        title={pickedList.length === 1 ? `移除 ${pickedList[0].name}？` : `移除 ${pickedList.length} 个供应商？`}
        description={`${pickedList.length === 1 ? "这将删除它的已保存配置。使用它的 Agent 可能切换到其他供应商或默认模型。" : "这将删除它们的已保存配置。使用它们的 Agent 可能切换到其他供应商或默认模型。"}\n${pickedList.map((p) => p.name).join("、")}`}
        action="移除"
        onConfirm={() => {
          const gone = pickedList;
          setRemovingPicked(false);
          removeAll.mutate(gone.map((p) => p.id), {
            onSuccess: (st) => {
              const left = st.unremoved ?? [];
              const removed = gone.filter((p) => !left.some((u) => u.id === p.id));
              const ok = removed.length === 1 ? `已移除 ${removed[0].name}` : `已移除 ${removed.length} 个供应商`;
              if (left.length) {
                setPicked(new Set(left.map((u) => u.id)));
                toast.warning(ok, { description: `${gone.find((p) => p.id === left[0].id)?.name ?? left[0].id} 未能删除：${left[0].error}` });
              } else {
                endPicking();
                toast.success(ok);
              }
            },
          });
        }}
      />
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`移除 ${removing?.name ?? ""}？`}
        description="它的密钥、账号与模型设置会一并移除，路由组里引用它的成员将不再可用。"
        action="移除"
        onConfirm={() => {
          if (!removing) return;
          const p = removing;
          remove.mutate(p.id, { onSuccess: () => { toast.success(`已移除 ${p.name}`); setEditing(null); } });
          setRemoving(null);
        }}
      />
    </div>
  );
}
