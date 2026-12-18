import { useState } from "react";
import { toast } from "sonner";
import { post } from "@/api/client";
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuTrigger } from "@/components/ui/context-menu";
import { copyText } from "@/utils/copy-text";
import { cn } from "cn";
import { asTyped, typedIds, type Draft } from "./draft";
import { chip } from "./models-field";
import { SeriesChips, type SeriesChip } from "./model-series";
import { byLine, seriesIn } from "./model-series.utils";
import { testLine, useModelTests } from "./use-model-tests";
import { ActionButton, EdInput, TextButton } from "@/components/editor-dialog";

type Listed = { id: string; name?: string };

// NewModelsField is a new provider's Models: ids typed, or picked from the
// list the vendor gives for the URL and key typed, and the models tested
// there, nothing saved to ask it
export function NewModelsField({ draft, set, onNote }: { draft: Draft; set: (d: Partial<Draft>) => void; onNote: (text: string) => void }) {
  const [listed, setListed] = useState<Listed[] | null>(null);
  const [said, setSaid] = useState<{ text: string; err?: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [filter, setFilter] = useState("");
  const [all, setAll] = useState(false);
  const ids = typedIds(draft.typed);
  const pick = (next: string[]) => set({ typed: next.join(", ") });
  const body = () => ({ ...asTyped(draft), preset: draft.preset, name: draft.name });
  const { tests, testing, test } = useModelTests(() => ({ ...body(), new: true }));
  const testModels = (models: string[]) => {
    const { chat, responses, anthropic, gemini, decide } = body();
    if (!(chat || responses || anthropic || gemini || decide)) return onNote("请先填写 Base URL");
    if (!models.length) return onNote("请先选择模型");
    onNote("");
    void test(models);
  };

  const fetchModels = async () => {
    const b = body();
    if (!(b.chat || b.responses || b.anthropic || b.gemini || b.decide || b.modelsURL)) return onNote("请先填写 Base URL");
    setBusy(true);
    setSaid({ text: "正在向供应商获取…" });
    try {
      const r = await post<{ models?: Listed[] }>("provider/list", b);
      const ms = r.models ?? [];
      setListed(ms);
      setSaid(ms.length ? null : { text: "供应商的列表是空的，请直接填写模型 ID。" });
    } catch (e) {
      setListed(null);
      setSaid({ text: e instanceof Error ? e.message : String(e), err: true });
    } finally {
      setBusy(false);
    }
  };

  const f = filter.trim().toLowerCase();
  // past a dozen models of two series or more, grouped by series, each
  // line's newest version first, as a provider's editor has them
  const series = seriesIn(listed ?? []);
  const grouped = (listed?.length ?? 0) > 12 && series.length > 1;
  const byId = new Map((listed ?? []).map((m) => [m.id, m]));
  const ordered = grouped ? series.flatMap((s) => s.ids.flatMap((id) => byId.get(id) ?? []).sort(byLine)) : (listed ?? []);
  const match = ordered.filter((m) => !f || m.id.toLowerCase().includes(f) || (m.name ?? "").toLowerCase().includes(f));
  const matched = new Set(match.map((m) => m.id));
  // past 120 only the picked are drawn, till the rest are asked for
  let shown = 0, hidden = 0;
  const chips = match.flatMap((m): SeriesChip[] => {
    const on = ids.includes(m.id);
    if (shown >= 120 && !f && !all && !on) {
      hidden++;
      return [];
    }
    shown++;
    const t = tests[m.id];
    const lines = [m.name ? m.id : "", ...(m.id in tests ? testLine(t) : [])].filter(Boolean);
    return [{
      id: m.id,
      node: <ContextMenu key={m.id}>
        <ContextMenuTrigger asChild>
          <button type="button" title={lines.join("\n") || undefined} aria-pressed={on} onClick={() => pick(on ? ids.filter((x) => x !== m.id) : [...ids, m.id])} className={cn(chip, on && "border-primary/45 bg-primary-soft text-primary hover:border-primary/60 hover:text-primary")}>
            <span className={cn("-mr-px text-[10px]", !on && "invisible")} aria-hidden>✓</span>
            <span className="truncate">{m.name || m.id}</span>
            {m.id in tests && <span className={cn("size-1.5 shrink-0 rounded-full", !t ? "animate-pulse bg-text-faint" : t.queued ? "bg-warning" : t.ok ? "bg-success" : "bg-destructive")} />}
          </button>
        </ContextMenuTrigger>
        <ContextMenuContent>
          <ContextMenuItem onSelect={() => void copyText(m.id).then(() => toast.success(`已复制 ${m.id}`), (e: Error) => toast.error("复制 ID 失败", { description: e.message }))}>复制 ID</ContextMenuItem>
          <ContextMenuItem onSelect={() => testModels([m.id])}>测试这个模型</ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>,
    }];
  });
  const picked = ids.filter((id) => listed?.some((m) => m.id === id)).length;

  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <EdInput className="min-w-40 flex-1" value={draft.typed} placeholder="模型 ID，逗号分隔 · 例如 gpt-5.5, claude-sonnet-5" onChange={(e) => set({ typed: e.target.value })} />
        <ActionButton busy={busy} onClick={fetchModels} title="用所填 URL 和密钥获取供应商的模型列表供勾选；不保存任何内容">获取模型</ActionButton>
        <ActionButton busy={testing} onClick={() => testModels(ids)} title={"用所填 URL 和密钥向填写或勾选的每个模型发一个极小请求，找出无响应的模型；不保存任何内容\n右键点击列表里的模型可单独测试它"}>测试模型</ActionButton>
      </div>
      {said && <span className={cn("text-[11px]", said.err ? "text-destructive" : "text-text-secondary")}>{said.text}</span>}
      {listed && listed.length > 0 && (
        <>
          {listed.length > 24 && <EdInput value={filter} placeholder={`筛选 ${listed.length} 个模型…`} onChange={(e) => setFilter(e.target.value)} onKeyDown={(e) => e.stopPropagation()} />}
          <div className="flex items-center gap-1">
            <span className="text-[11px] text-text-secondary tabular-nums">已选 {picked} / {listed.length}</span>
            <span className="flex-1" />
            <TextButton onClick={() => pick([...ids, ...match.map((m) => m.id).filter((id) => !ids.includes(id))])}>{f ? "选中筛选结果" : "全选"}</TextButton>
            <TextButton onClick={() => pick(ids.filter((id) => !listed.some((m) => m.id === id)))}>全不选</TextButton>
          </div>
          <div className={cn("flex max-h-[min(320px,45vh)] overflow-y-auto overscroll-contain p-px", grouped ? "flex-col gap-2" : "flex-wrap gap-1")}>
            {grouped ? (
              <SeriesChips
                series={series}
                chips={chips}
                isOn={(id) => ids.includes(id)}
                pickable={(s) => s.ids.filter((id) => matched.has(id))}
                filtered={!!f}
                onPick={(group, on) => pick(on ? [...ids, ...group.filter((id) => !ids.includes(id))] : ids.filter((id) => !group.includes(id)))}
              />
            ) : (
              chips.map((c) => c.node)
            )}
            {hidden > 0 && (
              <button type="button" onClick={() => setAll(true)} className={cn(chip, "self-start border-transparent bg-transparent pl-[9px]")}>
                显示其余 {hidden} 个
              </button>
            )}
            {f && !match.length && <span className="text-[11px] text-text-secondary">没有匹配“{filter.trim()}”的模型。</span>}
          </div>
        </>
      )}
    </div>
  );
}
