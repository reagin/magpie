import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, Boxes, Plus, Search } from "lucide-react";
import { Navigate, useNavigate, useParams } from "react-router";
import { toast } from "sonner";
import { arrangeProviders, deleteProviders, setProviderOn, type Provider } from "@/api/providers.api";
import { getUsage } from "@/api/usage.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { List, ListSkeleton } from "@/components/list";
import { Page, PageBar, StickyBar } from "@/components/page";
import { PickBar, PickRow } from "@/components/pick-bar";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useAllowances } from "@/hooks/use-allowances";
import { useArrive } from "@/hooks/use-arrive";
import { usePicking } from "@/hooks/use-picking";
import { AddPanel } from "./add-panel";
import { ProviderSheet, type Editing } from "./editor";
import { cardOf, columnsOf } from "./provider-facts";
import { ProviderRow } from "./provider-row";
import { ProvidersSummary } from "./providers-summary";
import { useProviderChange, useProviders } from "./use-providers";

// a provider's second line while picking: its account or host, and its models
function pickSub(p: Provider) {
  const n = p.models.filter((m) => m.on).length;
  const draws = p.drawIds?.length ?? 0;
  return [p.account?.user ?? p.host, n ? `${n} 个模型` : draws ? `${draws} 个图像模型` : ""].filter(Boolean).join(" · ");
}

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
  const [editing, setEditing] = useState<Editing>(null);
  const [removingPicked, setRemovingPicked] = useState(false);

  const arrange = useProviderChange<string[]>("调整顺序失败", arrangeProviders);
  const toggle = useProviderChange<{ id: string; on: boolean }>("切换供应商失败", ({ id, on }) => setProviderOn(id, on));
  const removeAll = useProviderChange("移除供应商失败", deleteProviders);

  const providers = q.data?.providers ?? [];
  // what each served today, and what its accounts have left
  const usage = useQuery({ queryKey: ["usage", "summary", "today"], queryFn: ({ signal }) => getUsage("today", signal), refetchInterval: 30_000 });
  // opening the page asks the vendors, as the Usage page does, so the
  // rows' allowances are the accounts' as they are now
  const allowances = useAllowances(true);
  const todayOf = useMemo(() => new Map((usage.data?.providers ?? []).map((s) => [s.id, s])), [usage.data]);
  const allowanceOf = (id: string) => (allowances.data ?? []).filter((a) => a.provider === id);
  // the rows' end columns any provider fills, so none takes room for nothing
  const cols = columnsOf(
    providers.map((p) => ({ p, today: todayOf.get(p.id), card: cardOf(p, allowanceOf(p.id)) })),
    allowances.isPending,
  );
  const byID = useMemo(() => new Map(providers.map((p) => [p.id, p])), [providers]);
  const ids = useMemo(() => providers.map((p) => p.id), [providers]);
  const arrive = useArrive(q.isSuccess ? ids : null);
  const needle = query.trim().toLowerCase();
  const filtered = needle ? providers.filter((p) => `${p.name} ${p.id} ${p.host}`.toLowerCase().includes(needle)) : null;

  // the rows shown, in the page's order: a search hides some
  const shown = (filtered ?? providers).map((p) => p.id);
  // Select: the providers picked to remove together
  const { picked, pick, pickRow, start: startPicking, end: endPicking, keep } = usePicking(shown, removingPicked);
  const pickedList = picked ? providers.filter((p) => picked.has(p.id)) : [];

  const openAdding = () => {
    endPicking();
    setFind("");
    navigate("/providers/add");
  };
  // back to the providers added, where the one just added shows
  const back = () => navigate("/providers", { replace: true });

  // switching views keeps the bar where it was: stuck at the top, the view
  // switched to starts right under it, not as deep as the last one was read
  const scroller = useRef<HTMLDivElement>(null);
  const strip = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const s = scroller.current;
    if (!s) return;
    const style = getComputedStyle(s);
    const top = strip.current ? strip.current.offsetTop + strip.current.offsetHeight + parseFloat(style.rowGap) : parseFloat(style.paddingTop);
    if (s.scrollTop > top) s.scrollTop = top;
  }, [adding]);
  if (view && !adding) return <Navigate to="/providers" replace />;

  const row = (p: Provider, handle?: Handle) => picked ? (
    <PickRow icon={<ProviderIcon name={p.icon} className="size-[22px]" />} name={p.name || p.id} sub={pickSub(p)} picked={picked.has(p.id)} onPick={(range) => pickRow(p.id, range)} />
  ) : (
    <ProviderRow
      provider={p}
      handle={handle}
      onOpen={() => setEditing({ id: p.id })}
      onToggle={(on) => toggle.mutate({ id: p.id, on })}
      today={todayOf.get(p.id)}
      allowances={allowanceOf(p.id)}
      allowancesLoading={allowances.isPending}
      cols={cols}
    />
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* as on the keys page: the figures first, then the bar and the list
          it works on, or the catalog to add from; the page scrolls as one,
          the bar staying at its top once the figures go under it. The
          figures stay in either view, so switching changes the bar in
          place and what is under it, never where the bar is */}
      <Page ref={scroller} className="relative">
        {q.isSuccess && providers.length > 0 && (
          <div ref={strip}>
            <ProvidersSummary providers={providers} usage={usage.data} allowances={allowances.data ?? []} />
          </div>
        )}
        <StickyBar>
          <PageBar>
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
                    <PickBar shown={shown} picked={picked} noun="供应商" action="移除" onPick={pick} onAct={() => setRemovingPicked(true)} onDone={endPicking} />
                  ) : (
                    <>
                      <Button variant="ghost" onClick={openAdding}><Plus />添加供应商</Button>
                      <span className="flex-1" />
                      {providers.length > 0 && (
                        <Button variant="ghost" title="勾选供应商，一起移除" onClick={startPicking}>选择</Button>
                      )}
                    </>
                  )}
                </div>
                <Input key="query" className="w-[220px] max-sm:flex-1" placeholder="查找供应商" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="查找供应商" />
              </>
            )}
          </PageBar>
        </StickyBar>
        {q.isPending ? (
          <ListSkeleton />
        ) : q.isError ? (
          <RegionError title="读取供应商失败" error={q.error} />
        ) : adding ? (
          <AddPanel state={q.data} query={find} onOpen={(id) => setEditing({ id })} onAdded={back} />
        ) : providers.length === 0 ? (
          <List><RegionEmpty icon={Boxes} title="还没有供应商" /></List>
        ) : filtered && !filtered.length ? (
          <List><RegionEmpty icon={Search} title="没有匹配的供应商" /></List>
        ) : filtered || picked ? (
          <List>{(filtered ?? providers).map((p) => <div key={p.id}>{row(p)}</div>)}</List>
        ) : (
          <SortableList
            className="divide-y divide-hairline overflow-hidden rounded-card border bg-card"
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
      </Page>
      <ProviderSheet editing={editing} onEditing={setEditing} onAdded={() => adding && back()} />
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
                keep(left.map((u) => u.id));
                toast.warning(ok, { description: `${gone.find((p) => p.id === left[0].id)?.name ?? left[0].id} 未能删除：${left[0].error}` });
              } else {
                endPicking();
                toast.success(ok);
              }
            },
          });
        }}
      />
    </div>
  );
}
