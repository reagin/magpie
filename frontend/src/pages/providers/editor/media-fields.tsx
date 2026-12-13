import { useState } from "react";
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuTrigger } from "@/components/ui/context-menu";
import { copyText } from "@/utils/copy-text";
import { cn } from "cn";
import { toast } from "sonner";
import { kindOf, type Draft, type EditorProvider } from "./draft";
import { KindMenu, KindTag } from "./model-kind";
import { chip } from "./models-field";
import { ActionButton, EdInput, Field } from "@/components/editor-dialog";

type HiddenKey = "hiddenDrawers" | "hiddenVideomakers" | "hiddenApiModels";

// MediaChips is a row of a provider's models agents don't chat with, each
// ticked to be offered (the original's mediaChips): a click unticks it into
// draft[hidden]. Image and video models say on right-click what they make,
// where the provider lets the user say so.
function MediaChips({ p, draft, set, ids, hidden, names, kinds }: { p: EditorProvider; draft: Draft; set: (d: Partial<Draft>) => void; ids: string[]; hidden: HiddenKey; names?: Record<string, string>; kinds?: boolean }) {
  const off = draft[hidden];
  const [filter, setFilter] = useState("");
  const f = filter.trim().toLowerCase();
  // many (OpenRouter's image models): filtered, and Select all picks those shown
  const shown = f ? ids.filter((id) => id.toLowerCase().includes(f) || (names?.[id] ?? "").toLowerCase().includes(f)) : ids;
  const all = (on: boolean) => set({ [hidden]: [...off.filter((x) => !shown.includes(x)), ...(on ? [] : shown)] } as Partial<Draft>);
  return (
    <div className="flex flex-col gap-1.5">
      {ids.length > 1 && (
        <div className="flex gap-1.5">
          {ids.length > 12 && <EdInput className="max-w-[220px]" value={filter} placeholder={`筛选 ${ids.length} 个模型…`} onChange={(e) => setFilter(e.target.value)} aria-label="筛选模型" />}
          <ActionButton onClick={() => all(true)}>全选</ActionButton>
          <ActionButton onClick={() => all(false)}>全不选</ActionButton>
        </div>
      )}
      {/* as the chat models' list: capped, scrolling inside */}
      <div className="flex max-h-[min(160px,30vh)] flex-wrap gap-1 overflow-y-auto p-px [scrollbar-width:none]">
        {shown.length === 0 && <span className="text-[11px] text-text-secondary">没有匹配的模型</span>}
        {shown.map((id) => {
          const on = !off.includes(id);
          const name = names?.[id];
          const button = (
            <button
              type="button"
              aria-pressed={on}
              title={name ? id : undefined}
              onClick={() => set({ [hidden]: on ? [...off, id] : off.filter((x) => x !== id) } as Partial<Draft>)}
              className={cn(chip, on && "border-primary/45 bg-primary-soft text-primary hover:border-primary/60 hover:text-primary")}
            >
              <span className={cn("-mr-px text-[10px]", !on && "invisible")} aria-hidden>✓</span>
              <span className="truncate">{name || id}</span>
              {kinds && <KindTag kind={kindOf(p, draft, id)} />}
            </button>
          );
          return (
            <ContextMenu key={id}>
              <ContextMenuTrigger asChild>{button}</ContextMenuTrigger>
              <ContextMenuContent>
                <ContextMenuItem onSelect={() => copyText(id).then(() => toast.success(`已复制 ${id}`), (e: Error) => toast.error("复制 ID 失败", { description: e.message }))}>复制 ID</ContextMenuItem>
                {kinds && p.marksKinds && <KindMenu p={p} draft={draft} set={set} id={id} />}
              </ContextMenuContent>
            </ContextMenu>
          );
        })}
      </div>
    </div>
  );
}

// MediaFields are a provider's models agents don't chat with, each kind a
// row under Models as the original lists them: image and video models,
// then embedding, rerank and audio ones with the path they are asked on
export function MediaFields({ p, draft, set }: { p: EditorProvider; draft: Draft; set: (d: Partial<Draft>) => void }) {
  const retrieval: [string, string[] | undefined, string, Record<string, string> | undefined][] = [
    ["嵌入模型", p.embedIds, "/v1/embeddings", undefined],
    ["重排序模型", p.rerankIds, "/v1/rerank", undefined],
    ["语音转文字", p.transcribeIds, "/v1/audio/transcriptions", p.audioNames],
    ["文字转语音", p.speechIds, "/v1/audio/speech", p.audioNames],
  ];
  return (
    <>
      {!!p.drawIds?.length && (
        <Field
          label="图像模型"
          hint={p.drawPicks ? "ChatGPT 的生图后端自己决定用哪个 GPT Image 版本，也不告诉是哪个；要自己选版本，请用 OpenAI API Key" : "MCP 页内置工具的生图模型只在已勾选的里选。Agent 不与它们对话，故不在模型列表中。"}
        >
          <MediaChips p={p} draft={draft} set={set} ids={p.drawIds} hidden="hiddenDrawers" names={p.drawNames} kinds />
        </Field>
      )}
      {!!p.filmIds?.length && (
        <Field label="视频模型" hint="生成视频时只提供已勾选的。Agent 不与它们对话，故不在模型列表中。">
          <MediaChips p={p} draft={draft} set={set} ids={p.filmIds} hidden="hiddenVideomakers" kinds />
        </Field>
      )}
      {retrieval.map(([label, ids, path, names]) =>
        ids?.length ? (
          <Field key={label} label={label} hint={`通过 ${path} 调用，如 ${p.id}/${ids[0]}`}>
            <MediaChips p={p} draft={draft} set={set} ids={ids} hidden="hiddenApiModels" names={names} />
          </Field>
        ) : null,
      )}
    </>
  );
}
