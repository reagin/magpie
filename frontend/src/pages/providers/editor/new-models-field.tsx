import { useState } from "react";
import { post } from "@/api/client";
import { cn } from "cn";
import { asTyped, typedIds, type Draft } from "./draft";
import { chip } from "./models-field";
import { ActionButton, EdInput, TextButton } from "@/components/editor-dialog";

type Listed = { id: string; name?: string };

// NewModelsField is a new provider's Models: ids typed, or picked from the
// list the vendor gives for the URL and key typed, nothing saved to ask it
export function NewModelsField({ draft, set, onNote }: { draft: Draft; set: (d: Partial<Draft>) => void; onNote: (text: string) => void }) {
  const [listed, setListed] = useState<Listed[] | null>(null);
  const [said, setSaid] = useState<{ text: string; err?: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [filter, setFilter] = useState("");
  const [all, setAll] = useState(false);
  const ids = typedIds(draft.typed);
  const pick = (next: string[]) => set({ typed: next.join(", ") });

  const fetchModels = async () => {
    const body = { ...asTyped(draft), preset: draft.preset, name: draft.name };
    if (!body.chat && !body.responses && !body.anthropic && !body.modelsURL) return onNote("请先填写 Base URL");
    setBusy(true);
    setSaid({ text: "正在向供应商获取…" });
    try {
      const r = await post<{ models?: Listed[] }>("provider/list", body);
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
  const match = (listed ?? []).filter((m) => !f || m.id.toLowerCase().includes(f) || (m.name ?? "").toLowerCase().includes(f));
  // past 120 only the picked are drawn, till the rest are asked for
  let shown = 0, hidden = 0;
  const chips = match.flatMap((m) => {
    const on = ids.includes(m.id);
    if (shown >= 120 && !f && !all && !on) {
      hidden++;
      return [];
    }
    shown++;
    return [
      <button key={m.id} type="button" title={m.name ? m.id : undefined} aria-pressed={on} onClick={() => pick(on ? ids.filter((x) => x !== m.id) : [...ids, m.id])} className={cn(chip, on && "border-primary/45 bg-primary-soft text-primary hover:border-primary/60 hover:text-primary")}>
        <span className={cn("-mr-px text-[10px]", !on && "invisible")} aria-hidden>✓</span>
        <span className="truncate">{m.name || m.id}</span>
      </button>,
    ];
  });
  const picked = ids.filter((id) => listed?.some((m) => m.id === id)).length;

  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex items-center gap-2">
        <EdInput value={draft.typed} placeholder="模型 ID，逗号分隔 · 例如 gpt-5.5, claude-sonnet-5" onChange={(e) => set({ typed: e.target.value })} />
        <ActionButton busy={busy} onClick={fetchModels} title="用所填 URL 和密钥获取供应商的模型列表供勾选；不保存任何内容">获取模型</ActionButton>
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
          <div className="flex max-h-[220px] flex-wrap gap-1.5 overflow-y-auto overscroll-contain">
            {chips}
            {hidden > 0 && (
              <button type="button" onClick={() => setAll(true)} className={cn(chip, "border-transparent bg-transparent pl-[9px]")}>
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
