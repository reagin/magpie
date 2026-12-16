import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, Plus, Search, Waypoints } from "lucide-react";
import { toast } from "sonner";
import { addTemplate, arrangeGroups, copyGroup, getGroupSavings, getGroupTokens, saveGroup, shareGroup, type Group, type GroupDraft, type Template } from "@/api/groups.api";
import { List, ListSkeleton, SectionLabel } from "@/components/list";
import type { Opener } from "@/components/name-link";
import { Page, PageBar } from "@/components/page";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { useArrive } from "@/hooks/use-arrive";
import { ProviderSheet, type Editing } from "@/pages/providers/editor";
import { useProviders } from "@/pages/providers/use-providers";
import { cn } from "cn";
import { GroupDialog, GroupRemoveDialog } from "./group-dialog";
import { GroupRow } from "./group-row";
import { GroupsSettings } from "./groups-settings";
import { PoolsSection } from "./pools-section";
import { SavingsCard } from "./savings-card";
import { TemplateCards } from "./template-cards";
import { tplMembers, tplName, tplNeed, tplNote } from "./templates";
import { useGroupChange, useGroups } from "./use-groups";

// what a group is saved as: as it was read, without what the page adds
const draftOf = (g: Group): GroupDraft => {
  const { ready: _r, memberInfo: _m, ref: _f, ...was } = g;
  void _r; void _m; void _f;
  return { ...was, routing: g.routing ?? "" };
};

// a group's words a filter matches: its name, id, and its members
const hay = (g: Group) => [g.name, g.id, g.ref, ...g.members, ...g.memberInfo.map((m) => `${m.name ?? ""} ${m.model ?? ""}`)].join(" ").toLowerCase();

export function GroupsPage() {
  const q = useGroups();
  // each group's tokens a day and what it saved this week
  const tokens = useQuery({ queryKey: ["groups", "tokens"], queryFn: ({ signal }) => getGroupTokens(signal), refetchInterval: 60_000 });
  const savings = useQuery({ queryKey: ["groups", "savings"], queryFn: ({ signal }) => getGroupSavings(signal), refetchInterval: 60_000 });
  const [editing, setEditing] = useState<Group | null>(null);
  const [adding, setAdding] = useState(false);
  const [seed, setSeed] = useState<GroupDraft | null>(null);
  const [removing, setRemoving] = useState<Group | null>(null);
  const [query, setQuery] = useState("");
  // a provider named on the page, its editor open over it
  const [provider, setProvider] = useState<Editing>(null);
  const providers = useProviders();
  const arrange = useGroupChange<string[]>("调整顺序失败", arrangeGroups);
  const save = useGroupChange<GroupDraft>("保存路由组失败", saveGroup);
  const template = useGroupChange<{ kind: string; name: string }>("添加路由组失败", addTemplate);
  const copy = useGroupChange<{ id: string; name: string }>("复制路由组失败", copyGroup);

  const groups = useMemo(() => (q.data?.groups ?? []).filter((g) => !g.hidden), [q.data]);
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const shown = words.length ? groups.filter((g) => words.every((w) => hay(g).includes(w))) : groups;
  const byID = useMemo(() => new Map(groups.map((g) => [g.id, g])), [groups]);
  const ids = useMemo(() => groups.map((g) => g.id), [groups]);
  const arrive = useArrive(q.isSuccess ? ids : null);
  const models = q.data?.models ?? [];
  const templates = q.data?.templates ?? [];
  // cards while the user has no group of their own, a menu by New group after
  const own = groups.some((g) => !g.auto);
  const carding = !own && !words.length && templates.length > 0;
  const on = groups.filter((g) => !g.disabled).length;
  const openProvider: Opener = (id) => (id && providers.data?.providers.some((p) => p.id === id) ? () => setProvider({ id }) : undefined);

  // filtered, the groups shown take the places they had among them all
  const reorder = (order: string[]) => {
    const moved = new Set(order);
    let i = 0;
    arrange.mutate(ids.map((id) => (moved.has(id) ? order[i++] : id)));
  };
  const toggle = (g: Group, enabled: boolean) => save.mutate({ ...draftOf(g), disabled: !enabled, from: g.id });
  const addFrom = (t: Template) => {
    const name = tplName(t);
    template.mutate({ kind: t.kind, name }, { onSuccess: () => toast.success(`已添加 ${name}`) });
  };
  const editFrom = (t: Template) => setSeed({ ...draftOf(t.group as Group), name: tplName(t), template: t.kind });
  const share = async (g: Group) => {
    try {
      const st = await shareGroup(g.id);
      await navigator.clipboard.writeText(st.shared ?? "");
      toast.success(`已复制 ${g.name || g.id} 的文字`);
    } catch (e) {
      toast.error("复制为文字失败", { description: (e as Error).message });
    }
  };

  return (
    <Page>
      {/* the bar heads the block under it, in the page's section label:
          the templates while there is no group of one's own, the groups'
          count after. Its actions sit at its end, adding last, so adding
          keeps the top right corner whatever the page holds */}
      <PageBar className="@container/bar gap-2">
        <SectionLabel className={cn("min-w-0 flex-1", groups.length > 1 && "@max-xl/bar:hidden")}>
          {carding ? (
            <>从模板开始<span className="@max-2xl/bar:hidden">：用你自己的模型组成，一键添加</span></>
          ) : groups.length ? (
            <span className="tabular-nums">{groups.length} 个组 · {on} 个开启</span>
          ) : null}
        </SectionLabel>
        {groups.length > 1 && (
          <div className="relative w-[220px] @max-xl/bar:w-auto @max-xl/bar:flex-1">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-text-faint" />
            <Input className="pl-8" placeholder="筛选路由组和模型" value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={(e) => e.key === "Escape" && setQuery("")} aria-label="筛选路由组和模型" />
          </div>
        )}
        {own && templates.length > 0 && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost">模板<ChevronDown /></Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-64">
              {templates.map((t) => (
                <DropdownMenuItem key={t.kind} disabled={!!t.need} title={t.need ? tplNeed(t) : `${tplNote(t)}\n${tplMembers(t, models)}`} onSelect={() => editFrom(t)}>
                  <Plus />
                  {tplName(t)}
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        {/* beside a search, a narrow bar gives it the heading's room, then
            the label's noun */}
        <Button variant="ghost" aria-label="添加路由组" onClick={() => setAdding(true)} title="用任意模型新建一个路由组，Agent 会把它当作一个模型来选"><Plus /><span>添加<span className={cn(groups.length > 1 && "@max-md/bar:hidden")}>路由组</span></span></Button>
      </PageBar>
      {q.isPending ? (
        <ListSkeleton rows={3} />
      ) : q.isError ? (
        <RegionError title="读取路由组失败" error={q.error} />
      ) : (
        <>
          {/* the templates right under the bar that names them, the way in
              while there is no group of one's own */}
          {carding && <TemplateCards templates={templates} models={models} onAdd={addFrom} onEdit={editFrom} />}
          <SavingsCard />
          {groups.length === 0 ? (
            templates.length === 0 && <List><RegionEmpty icon={Waypoints} title="还没有路由组" /></List>
          ) : !shown.length ? (
            <List><RegionEmpty icon={Search} title={`没有和“${query.trim()}”匹配的路由组`} /></List>
          ) : (
            <SortableList
              className="divide-y divide-hairline overflow-hidden rounded-card border bg-card"
              ids={shown.map((g) => g.id)}
              arrive={arrive}
              itemLabel={(id) => byID.get(id)?.name ?? id}
              onReorder={reorder}
              renderItem={(id, handle) => {
                const g = byID.get(id);
                if (!g) return null;
                const name = g.name || g.id;
                return (
                  <GroupRow
                    group={g}
                    handle={handle}
                    tokens={tokens.data?.groups[g.id]}
                    saving={savings.data?.[g.id]}
                    openProvider={openProvider}
                    onEdit={() => setEditing(g)}
                    onToggle={(v) => toggle(g, v)}
                    onCopy={() => copy.mutate({ id: g.id, name: `${name} 副本` }, { onSuccess: () => toast.success(`已复制 ${name}`) })}
                    onShare={() => void share(g)}
                    onDelete={() => setRemoving(g)}
                  />
                );
              }}
            />
          )}
          {q.data && <GroupsSettings st={q.data} />}
          <PoolsSection pools={q.data?.pools ?? []} />
        </>
      )}
      <GroupDialog
        open={adding || !!editing || !!seed}
        group={editing}
        seed={seed}
        models={models}
        onOpenChange={(o) => { if (!o) { setAdding(false); setEditing(null); setSeed(null); } }}
        onDelete={() => editing && setRemoving(editing)}
        openProvider={openProvider}
      />
      <GroupRemoveDialog group={removing} onClose={() => setRemoving(null)} onRemoved={() => setEditing(null)} />
      <ProviderSheet editing={provider} onEditing={setProvider} />
    </Page>
  );
}
