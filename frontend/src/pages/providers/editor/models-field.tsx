import { useRef, useState } from "react";
import { toast } from "sonner";
import { post } from "@/api/client";
import { providersKey, type Provider } from "@/api/providers.api";
import { Segmented } from "@/components/segmented";
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuTrigger } from "@/components/ui/context-menu";
import { copyText } from "@/utils/copy-text";
import { formatAgo, formatWindow } from "@/utils/format";
import { useQueryClient } from "@tanstack/react-query";
import { cn } from "cn";
import { asTyped, chosenIds, dashedIds, kindOf, listsFree, servedIds, servesMode, type Draft, type EditorProvider, type Serves } from "./draft";
import { KindMenu, KindTag } from "./model-kind";
import { SeriesChips, type SeriesChip } from "./model-series";
import { byLine, seriesIn } from "./model-series.utils";
import { testLine, useModelTests } from "./use-model-tests";
import { ActionButton, EdInput, Hint, Tick } from "@/components/editor-dialog";

type Model = Provider["models"][number] & { best?: boolean; noAPI?: boolean; free?: boolean | string; zero?: boolean; disabled?: string };

const BEST_TIP = "每系最新：Agent 看到它列表里每个系列最新的模型（虚线框），最多 24 个。之后上了更新的，会自动替换旧的";
const FREE_TIP = "仅免费：Agent 看到它列表里所有免费的模型（虚线框）。每 6 小时重新拉一次列表，之后变免费的会自动加入，不再免费的会自动移出";

const ctxTag = (n?: number, name?: string) => (!n || n < 1e6 || /\b\d+M\b/.test(name ?? "") ? null : `${Number.isInteger(n / 1e6) ? n / 1e6 : (n / 1e6).toFixed(1)}M`);

export const chip = "inline-flex h-6 max-w-full shrink-0 cursor-pointer items-center gap-[5px] rounded-full border border-border bg-card pr-[9px] pl-[7px] text-[11.5px] text-muted-foreground transition-colors outline-none hover:border-muted-foreground hover:text-foreground focus-visible:border-primary active:translate-y-px";
const badge = "rounded-[4px] bg-pill px-1 text-[9px] leading-[14px] text-text-secondary";

// ModelsField is what a provider gives the agents: the vendor's list, the
// models picked, the newest of each family, the free ones, or none. A
// copy is tested as its form has it, with the key of the one it copies,
// before it is added.
export function ModelsField({ p, draft, set, copy }: { p: EditorProvider; draft: Draft; set: (d: Partial<Draft>) => void; copy?: boolean }) {
  const qc = useQueryClient();
  const models = p.models as Model[];
  const [filter, setFilter] = useState("");
  const [showAll, setShowAll] = useState(false);
  const [unpickedShown, setUnpickedShown] = useState(false);
  const [fetching, setFetching] = useState(false);
  const { tests, testing, test } = useModelTests(() => (copy ? { ...asTyped(draft), new: true, copyOf: p.id, preset: draft.preset, name: draft.name } : { ...asTyped(draft), id: p.id }));
  // a provider of several keys on has each model asked on every one
  const every = !p.account && p.keyList.filter((k) => k.on).length > 1;
  const mode = servesMode(draft);
  const offerFree = draft.free || (models.some(listsFree) && !models.every(listsFree));

  const pickServes = (v: Serves) => {
    if (v !== "picked") set({ chosen: [], typed: "", none: v === "none", best: v === "best", free: v === "free", picking: false });
    else { set({ picking: !draft.chosen.length, best: false, free: false }); setUnpickedShown(false); }
  };

  const f = filter.trim().toLowerCase();
  const matches = (id: string, name?: string) => !f || id.toLowerCase().includes(f) || (name ?? "").toLowerCase().includes(f);
  const served = new Set(dashedIds(p, draft));
  const picksOnly = draft.chosen.length > 0 && !f && !unpickedShown;
  // the picks typed by hand, which the vendor's list doesn't have
  const own = draft.chosen.filter((id) => !models.some((m) => m.id === id));
  // past a dozen models of two series or more, the chips are grouped by
  // series, each line's newest version first
  const series = seriesIn([...models, ...own.map((id) => ({ id }))]);
  const grouped = models.length > 12 && series.length > 1;
  const byId = new Map(models.map((m) => [m.id, m]));
  const listed = grouped ? series.flatMap((s) => s.ids.flatMap((id) => byId.get(id) ?? []).sort(byLine)) : models;
  let shown = 0, hidden = 0, unpicked = 0;
  const chips: SeriesChip[] = [];
  for (const m of listed) {
    const on = draft.chosen.includes(m.id);
    if (!matches(m.id, m.name)) continue;
    if (picksOnly && !on) { unpicked++; continue; }
    if (shown >= 80 && !f && !showAll && !on) { hidden++; continue; }
    const free = listsFree(m);
    // marked by its whole window, prompt and reply together
    const ctx = ctxTag(m.whole ?? m.context, m.name);
    const holds = m.context ? `上下文 ${formatWindow(m.context, m.whole)}` : "";
    const t = tests[m.id];
    const lines = [m.name && m.name !== m.id ? m.id : ""];
    if (holds) lines.push(holds);
    if (served.has(m.id)) lines.push(draft.unlisted ? "路由分组会用到它：没有勾选任何模型时，用的是供应商的列表" : "Agent 能看到它：没有勾选任何模型时，用的是供应商的列表", "点击只选这个模型");
    else lines.push("右键：复制 ID、单独测试或标记类型");
    if (m.id in tests) lines.push(...testLine(t));
    chips.push({
      id: m.id,
      node: chipMenu(m.id, m.id,
      <button
        type="button"
        title={lines.filter(Boolean).join("\n")}
        aria-pressed={on}
        onClick={() => {
          set({ chosen: on ? draft.chosen.filter((x) => x !== m.id) : [...(served.has(m.id) ? [] : served), ...draft.chosen, m.id], none: true });
          setUnpickedShown(true);
        }}
        className={cn(chip, on && "border-primary/45 bg-primary-soft text-primary hover:border-primary/60 hover:text-primary", !on && served.has(m.id) && "border-dashed border-muted-foreground", (m.noAPI || m.disabled) && "opacity-50")}
      >
        <span className={cn("-mr-px text-[10px]", !on && "invisible")} aria-hidden>✓</span>
        <span className="truncate">{m.name && m.name !== m.id ? m.name : m.id}</span>
        <KindTag kind={kindOf(p, draft, m.id)} />
        {m.disabled && <span className={badge}>已停用</span>}
        {free && <span className={cn(badge, "bg-success-soft text-success")}>免费</span>}
        {ctx && <span className={badge} title={holds}>{ctx}</span>}
        {m.id in tests && <span className={cn("size-1.5 shrink-0 rounded-full", !t ? "animate-pulse bg-text-faint" : t.queued ? "bg-warning" : t.ok ? "bg-success" : "bg-destructive")} />}
      </button>),
    });
    shown++;
  }
  for (const id of own) {
    if (!matches(id)) continue;
    chips.push({
      id,
      node: chipMenu(`own:${id}`, id,
        <button type="button" title="手动添加；右键：复制 ID、单独测试或标记类型" onClick={() => set({ chosen: draft.chosen.filter((x) => x !== id), none: true })} className={cn(chip, "border-primary/45 bg-primary-soft text-primary")}>
          <span className="-mr-px text-[10px]" aria-hidden>＋</span>
          <span className="truncate">{id}</span>
          <KindTag kind={kindOf(p, draft, id)} />
        </button>),
    });
  }
  // a series' title: from the vendor's list it adds to what is served, as
  // a chip does
  const isOn = (id: string) => (draft.chosen.length ? draft.chosen.includes(id) : served.has(id));
  const pickSeries = (ids: string[], on: boolean) => {
    const base = draft.chosen.length ? draft.chosen : [...served];
    set({ chosen: on ? [...base, ...ids.filter((id) => !base.includes(id))] : base.filter((id) => !ids.includes(id)), none: true });
    setUnpickedShown(true);
  };

  // adding is always there to press: with nothing typed it marks the
  // field and goes to it, rather than sitting greyed out
  const typedBox = useRef<HTMLInputElement>(null);
  const [typedBad, setTypedBad] = useState(false);
  const add = () => {
    if (!draft.typed.trim()) {
      setTypedBad(true);
      typedBox.current?.focus();
      return;
    }
    set({ chosen: chosenIds(p, draft), typed: "" });
  };

  const refetch = async () => {
    setFetching(true);
    try {
      const r = await post<{ count: number; dropped?: string[] }>("provider/models", { ...asTyped(draft), id: p.id });
      toast.success(`${p.name}：${r.count} 个模型`);
      if (r.dropped?.length) set({ chosen: draft.chosen.filter((x) => !r.dropped!.includes(x)) });
      await qc.invalidateQueries({ queryKey: providersKey });
    } catch (e) {
      toast.error("获取模型失败", { description: e instanceof Error ? e.message : String(e) });
    } finally {
      setFetching(false);
    }
  };

  const copyId = (text: string) => copyText(text).then(() => toast.success(`已复制 ${text}`), (e: Error) => toast.error("复制 ID 失败", { description: e.message }));
  // a chip's right-click: its id copied, as the vendor names it and as
  // clients ask magpie for it (provider/model; a copy has no id of its own
  // yet), it tested alone, what it makes.
  // A plain function, not a component: one made here anew each render
  // would remount every chip.
  function chipMenu(key: string, id: string, children: React.ReactElement) {
    const full = `${p.id}/${id}`;
    return (
      <ContextMenu key={key}>
        <ContextMenuTrigger asChild>{children}</ContextMenuTrigger>
        <ContextMenuContent>
          <ContextMenuItem onSelect={() => void copyId(id)}>复制 ID</ContextMenuItem>
          {!copy && <ContextMenuItem title={full} onSelect={() => void copyId(full)}>复制完整 ID</ContextMenuItem>}
          <ContextMenuItem onSelect={() => void test([id])}>测试这个模型</ContextMenuItem>
          {p.marksKinds && <KindMenu p={p} draft={draft} set={set} id={id} />}
        </ContextMenuContent>
      </ContextMenu>
    );
  }
  // what Test models asks: the models the agents see, else, for a provider
  // that only draws, its ticked image models (the original's fallback)
  const servedNow = servedIds(p, draft);
  const testIds = servedNow.length ? servedNow : (p.drawIds ?? []).filter((id) => !draft.hiddenDrawers.includes(id));

  // where the list came from, said where it is fetched again, not under it
  const listFrom = draft.listOff ? "" : p.fetched && !p.listError ? `供应商列表，${formatAgo(p.fetched)}获取` : models.length ? "列表来自 models.dev" : "";
  const tested = Object.values(tests).some(Boolean);
  const failed = servedIds(p, draft).filter((id) => tests[id] && !tests[id]!.ok);

  return (
    <div className="flex flex-col gap-1.5">
      {/* how the list is served at the start, its quick picks at the end of
          the same row, at the switch's height; the filter, past a dozen
          models, on a row of its own */}
      <div className="flex flex-wrap items-center gap-1.5">
        <Segmented
          label="提供哪些模型"
          value={mode}
          onChange={pickServes}
          items={[
            { value: "list", label: "供应商列表", title: "提供供应商的列表，最多 24 个（虚线框），之后新上的模型也包括在内" },
            { value: "picked", label: "仅所选", title: "只提供勾选的模型" },
            { value: "best", label: "每系最新", title: BEST_TIP },
            ...(offerFree ? [{ value: "free" as const, label: "仅免费", title: FREE_TIP }] : []),
            { value: "none", label: "仅看用量", title: "不往它路由：Agent 和路由分组都不使用它的模型，之后新上的模型也不会加进来。余额和用量照常显示。" },
          ]}
        />
        {models.length > 1 && (
          <div className="ml-auto flex gap-1.5">
            <ActionButton
              className="h-[26px]"
              title="选中列出的、这个供应商能提供的所有模型（有筛选时只选筛出来的）"
              onClick={() => {
                const ids = models.filter((m) => !m.noAPI && (!f || m.id.toLowerCase().includes(f) || (m.name ?? "").toLowerCase().includes(f))).map((m) => m.id);
                set({ chosen: [...draft.chosen, ...ids.filter((id) => !draft.chosen.includes(id))], none: true });
              }}
            >
              全选
            </ActionButton>
            <ActionButton className="h-[26px]" title="取消选中所有模型" onClick={() => set({ chosen: [], none: true, picking: false })}>全不选</ActionButton>
            {tested && (
              <ActionButton
                className="h-[26px]"
                title={failed.length ? "取消选中上次测试失败的模型；测试通过的和未测试的保持选中" : "已测试的选中模型都有响应"}
                onClick={() => failed.length && set({ chosen: servedIds(p, draft).filter((id) => !failed.includes(id)), none: true })}
              >
                只选可用
              </ActionButton>
            )}
          </div>
        )}
      </div>
      {models.length > 12 && <EdInput className="max-w-[220px]" value={filter} placeholder={`筛选 ${models.length} 个模型…`} onChange={(e) => setFilter(e.target.value)} aria-label="筛选模型" />}
      <div className={cn("flex max-h-[min(320px,45vh)] overflow-y-auto p-px [scrollbar-width:none]", grouped ? "flex-col gap-2" : "flex-wrap gap-1")}>
        {grouped ? (
          <SeriesChips
            series={series}
            chips={chips}
            isOn={isOn}
            pickable={(s) => s.ids.filter((id) => matches(id, byId.get(id)?.name) && !byId.get(id)?.noAPI)}
            filtered={!!f}
            onPick={pickSeries}
          />
        ) : (
          chips.map((c) => c.node)
        )}
        {(hidden || unpicked) > 0 && (
          <button type="button" onClick={() => (unpicked ? setUnpickedShown(true) : setShowAll(true))} className={cn(chip, "self-start border-transparent bg-transparent pl-[9px]")}>
            显示其余 {hidden || unpicked} 个
          </button>
        )}
        {!models.length && !draft.chosen.length && <span className="text-[11px] text-text-secondary">供应商列表为空。重新获取模型，或输入一个模型 ID。</span>}
      </div>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <EdInput
          ref={typedBox}
          className="w-[180px] flex-none"
          value={draft.typed}
          placeholder="添加模型 ID…"
          aria-invalid={typedBad || undefined}
          onChange={(e) => { setTypedBad(false); set({ typed: e.target.value }); }}
          onBlur={() => setTypedBad(false)}
          onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(); } }}
          aria-label="添加模型 ID"
        />
        <ActionButton onClick={add} title="按 ID 添加列表里没有的模型（多个用逗号分隔）">添加模型</ActionButton>
        {!copy && <ActionButton busy={fetching} onClick={refetch} title={`${listFrom}\n用这里填的 Key 向供应商获取模型列表；Key 换了分组后再获取一次即可：新列表里没有的勾选会去掉，手动添加的 ID 保留`.trim()}>
          {p.fetched ? "重新获取模型" : "获取模型"}
        </ActionButton>}
        <ActionButton
          busy={testing}
          onClick={() => (testIds.length ? void test(testIds, every) : toast.error("请先选择模型。"))}
          title={!servedNow.length ? "这个供应商只有图像模型：测试已勾选的图像模型" : `向 Agent 可见的每个模型${every ? "，在每个开启的密钥上" : ""}发一个极小请求，找出无响应的模型${every ? "和用不了的密钥" : ""}\n右键点击某个模型可单独测试它`}
        >
          测试模型
        </ActionButton>
      </div>
      {p.listError && <Hint className="mt-0 text-warning">{p.listError}</Hint>}
      <Tick checked={draft.unlisted} onChange={(v) => set({ unlisted: v })} title="它的模型不出现在 Agent 的可选列表里；所在的路由分组仍会使用它们" className="self-start">只通过路由分组使用</Tick>
      {p.takesListOff && <Tick checked={!draft.listOff} onChange={(v) => set({ listOff: !v })} className="self-start">拉取模型列表</Tick>}
      {/* Only picked with none picked yet serves nothing: said in sight, not in the label's help */}
      {!draft.chosen.length && draft.picking && <Hint className="mt-0">请先选择模型</Hint>}
    </div>
  );
}

// modelsHint is what the models field's choice comes to, the help of its
// label: which of the provider's models the agents see, or the routing
// groups alone when it is left out of the agents' lists
export function modelsHint(draft: Draft): string {
  const mode = servesMode(draft);
  if (!draft.chosen.length && draft.picking) return "仅所选：只提供勾选的模型。点击模型可勾选";
  if (!draft.chosen.length && draft.none) return "全不选：Agent 和路由分组都不使用它的模型，余额和用量照常显示。点击模型可勾选";
  if (mode === "best" && !draft.unlisted) return BEST_TIP;
  if (mode === "free" && !draft.unlisted) return FREE_TIP;
  if (draft.unlisted) return draft.chosen.length ? "Agent 看不到这些模型，只有它们所在的路由分组会用到" : "供应商列表：Agent 看不到，模型所在的路由分组最多使用其中 24 个（虚线框）。点击虚线框的模型可单选，点击其他模型会把它加进来";
  return draft.chosen.length ? "Agent 看到的是已勾选的模型" : "供应商列表：Agent 看到最多 24 个模型（虚线框），之后新上的也会看到。点击虚线框的模型可单选，点击其他模型会把它加进来";
}
