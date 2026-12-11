import { toast } from "sonner";
import type { ModelKind } from "@/api/providers.api";
import { ContextMenuRadioGroup, ContextMenuRadioItem, ContextMenuSub, ContextMenuSubContent, ContextMenuSubTrigger } from "@/components/ui/context-menu";
import { kindOf, savedKind, type Draft, type EditorProvider } from "./draft";

// What a model makes, said by the user when the provider's model list
// doesn't (the original's KIND_NAMES and kindAct, #1399): staged in the
// draft (Draft.kinds) and sent with Save as modelPrefs[id].kind.

const KINDS: { v: ModelKind; name: string; note: string }[] = [
  { v: "", name: "自动", note: "按供应商的模型列表和模型名判断" },
  { v: "image", name: "生图模型", note: "用供应商的生图接口（/images/generations）生图，出现在「图像模型」里" },
  { v: "video", name: "视频模型", note: "用供应商的视频接口生成视频（POST /videos，再 GET /videos/<id>）" },
  { v: "speech", name: "语音合成模型", note: "用供应商的 /audio/speech 接口合成语音，出现在「文字转语音」里" },
  { v: "transcription", name: "语音识别模型", note: "用供应商的 /audio/transcriptions 接口识别语音，出现在「语音转文字」里" },
];

const TAGS: Record<Exclude<ModelKind, "">, string> = { image: "图片", video: "视频", speech: "语音合成", transcription: "语音识别" };

const SAVED: Record<ModelKind, string> = {
  "": "保存后 {model} 将按供应商的模型列表判断",
  image: "保存后 {model} 将作为生图模型",
  video: "保存后 {model} 将作为视频模型",
  speech: "保存后 {model} 将作为语音合成模型",
  transcription: "保存后 {model} 将作为语音识别模型",
};

const nameOf = (k: ModelKind) => KINDS.find((x) => x.v === k)!.name;

// KindTag is a chip's tag of what the user said its model makes, or none
export function KindTag({ kind }: { kind: ModelKind }) {
  if (!kind) return null;
  return (
    <span className="rounded-[4px] bg-pill px-1 text-[9px] leading-[14px] text-text-secondary" title={`已手动标记为${nameOf(kind)}；右键可修改`}>
      {TAGS[kind]}
    </span>
  );
}

// KindMenu is a chip's right-click submenu: what its model makes, the
// pick staged in the draft (a pick back to the saved one unstages it)
export function KindMenu({ p, draft, set, id }: { p: EditorProvider; draft: Draft; set: (d: Partial<Draft>) => void; id: string }) {
  const now = kindOf(p, draft, id);
  const pick = (v: string) => {
    const k = v as ModelKind;
    if (k === now) return;
    const kinds = { ...draft.kinds };
    if (k === savedKind(p, id)) delete kinds[id];
    else kinds[id] = k;
    set({ kinds });
    toast.success(SAVED[k].replace("{model}", id));
  };
  return (
    <ContextMenuSub>
      <ContextMenuSubTrigger title="供应商的模型列表没标明时，手动标记这个模型的类型">类型：{nameOf(now)}…</ContextMenuSubTrigger>
      <ContextMenuSubContent className="w-[300px]">
        <ContextMenuRadioGroup value={now} onValueChange={pick}>
          {KINDS.map((k) => (
            <ContextMenuRadioItem key={k.v || "auto"} value={k.v} className="flex-col items-start gap-0.5">
              <span>{k.name}</span>
              <span className="text-[11px] leading-snug text-muted-foreground">{k.note}</span>
            </ContextMenuRadioItem>
          ))}
        </ContextMenuRadioGroup>
      </ContextMenuSubContent>
    </ContextMenuSub>
  );
}
