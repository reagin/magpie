import { useState, type ReactNode } from "react";
import { AudioLines, Clapperboard, Globe, Image as ImageIcon, ScanEye, type LucideIcon } from "lucide-react";
import type { ModelRef } from "@/api/groups.api";
import type { SettingsState } from "@/api/settings.api";
import { List, ListRow, ListSkeleton, RowEditor, SectionLabel } from "@/components/list";
import { ChoiceField, modelChoices, NumberField, ToggleField, type Choice } from "@/components/settings-form";
import { StatusMark } from "@/components/status-mark";
import { useSettingSave, useSettings } from "@/hooks/use-settings";
import { effortWord } from "@/utils/effort-word";
import { SearchAPIs } from "./search-apis";

type Key = "searcher" | "imageGen" | "videoGen" | "vision" | "speechToText";

// Tool is one of magpie's own tools as its row shows it: the setting its
// model is picked with, the tools it gives agents, and which of them says
// whether it is listed now (MCPState.own)
type Tool = { key: Key; name: string; icon: LucideIcon; tools: string; own: string; about: string; choices: Choice[] };

// the tools by what they work on: the web, speech, images, videos
function toolsOf(s: SettingsState): Tool[] {
  const models = (m: ModelRef[], auto?: string) => modelChoices(m, auto);
  return [
    {
      key: "searcher",
      name: "网页搜索",
      icon: Globe,
      tools: "web_search · web_fetch",
      own: "web_search",
      about: "联网搜索、读取网页；也替不会搜索的模型搜索",
      // off here is no search model, the search APIs alone
      choices: models(s.searchChoices.flatMap((c) => c.models), s.searchAuto).map((c) => (c.value === "off" ? { ...c, label: "只用搜索 API" } : c)),
    },
    { key: "speechToText", name: "语音转文字", icon: AudioLines, tools: "transcribe_audio", own: "transcribe_audio", about: "把录音、语音消息转成文字；与设置 › 模型 › 语音转文字是同一个模型", choices: models(s.speechToTextModels, s.speechToTextAuto) },
    { key: "vision", name: "识图", icon: ScanEye, tools: "analyze_image", own: "analyze_image", about: "看图回答；也替不支持图片的模型描述图片", choices: models(s.visionModels, s.visionAuto) },
    { key: "imageGen", name: "生图", icon: ImageIcon, tools: "generate_image", own: "generate_image", about: "按提示词生成或修改图片", choices: models(s.imageGenModels, s.imageGenAuto) },
    { key: "videoGen", name: "视频", icon: Clapperboard, tools: "generate_video", own: "generate_video", about: "按提示词或图片生成短视频", choices: models(s.videoGenModels, s.videoGenAuto) },
  ];
}

// a setting under a tool's opened row: its name in a column, a hint on
// the name, its control beside it; a tall one (top) goes under its name
// on a phone
function Field({ label, hint, top, children }: { label: string; hint?: string; top?: boolean; children: ReactNode }) {
  return (
    <div className={top ? "grid items-start gap-1.5 sm:grid-cols-[96px_1fr] sm:gap-3" : "grid grid-cols-[96px_1fr] items-center gap-3"}>
      <span className={top ? "pt-1.5 text-xs text-muted-foreground" : "text-xs text-muted-foreground"} title={hint}>{label}</span>
      <div className="flex min-h-7 min-w-0 items-center">{children}</div>
    </div>
  );
}

// effortChoices are a model's reasoning levels to pick from, after its
// default; a pick the model has no level of reads as the one it comes to
function effortChoices(levels: string[], picked?: string, now?: string): Choice[] {
  const out = [{ value: "", label: "默认" }, ...levels.map((l) => ({ value: l, label: effortWord(l) }))];
  if (picked && !levels.includes(picked)) out.push({ value: picked, label: now ? `${effortWord(picked)}（按${effortWord(now)}）` : effortWord(picked) });
  return out;
}

// Short holds settings short enough to go two to a line, where the opened
// row is wide enough; the switches paired, a tall one after them alone
function Short({ children }: { children: ReactNode }) {
  return (
    <div className="@container">
      <div className="grid gap-x-8 gap-y-3 @xl:grid-cols-2">{children}</div>
    </div>
  );
}

const minutes = { min: 1, max: 60, empty: 5, unit: "分钟" };

// BuiltinTools are magpie's own tools the router gives beside the servers:
// web search, speech to text, image recognition and generation, video
// generation. Each row is
// its tools, whether they are listed now, and the model it runs on, picked
// in place; it opens to the rest of its settings, each saved as it
// changes. A tool with no model, or turned off, isn't listed to agents.
export function BuiltinTools({ own }: { own: Record<string, boolean> }) {
  const q = useSettings();
  const save = useSettingSave();
  const [open, setOpen] = useState<Key | null>(null);
  if (!q.data) return <ListSkeleton rows={4} />;
  const s = q.data;
  const searchEfforts = s.searchEfforts ?? [];
  const visionEfforts = s.visionEfforts ?? [];
  const extra: Partial<Record<Key, ReactNode>> = {
    searcher: (
      <>
        <Short>
          <Field label="优先使用" hint="搜索模型和搜索 API 都能用时先用哪个，失败再换另一个">
            <ChoiceField label="优先使用" value={s.searchFirst} onChange={(v) => save("searchFirst", v)} choices={[{ value: "", label: "搜索模型" }, { value: "api", label: "搜索 API" }]} />
          </Field>
          <Field label="代搜所有模型" hint="自带搜索的模型也由 magpie 搜索，不再用供应商自己的搜索">
            <ToggleField label="代搜所有模型" checked={s.searchAll} onChange={(v) => save("searchAll", v)} />
          </Field>
          <Field label="结果条数" hint="搜索没指定条数时返回几条">
            <NumberField label="结果条数" value={s.searchCount} onCommit={(v) => save("searchCount", v)} min={1} max={20} empty={6} unit="条" />
          </Field>
          <Field label="搜索时读网页" hint="给没有读网页工具的搜索加上 web_fetch。网页内容可能引导模型访问其他地址，默认关闭">
            <ToggleField label="搜索时读网页" checked={s.searchFetch} onChange={(v) => save("searchFetch", v)} />
          </Field>
          {searchEfforts.length > 0 && (
            <Field label="推理强度" hint="搜索模型搜索时的推理强度">
              <ChoiceField select label="搜索推理强度" value={s.searcherEffort} onChange={(v) => save("searcherEffort", v)} choices={effortChoices(searchEfforts, s.searcherEffort, s.searchEffortNow)} className="w-40" />
            </Field>
          )}
        </Short>
        <Field label="搜索 API" top>
          <div className="min-w-0 flex-1">
            <SearchAPIs apis={s.searchAPIs} vendors={s.searchVendors} />
          </div>
        </Field>
      </>
    ),
    imageGen: (
      <Short>
          <Field label="分辨率" hint="Agent 没指定尺寸时使用">
            <ChoiceField label="图片分辨率" value={s.imageResolution} onChange={(v) => save("imageResolution", v)} choices={[{ value: "", label: "默认" }, { value: "1K", label: "1K" }, { value: "2K", label: "2K" }, { value: "4K", label: "4K" }]} />
          </Field>
          <Field label="超时" hint="等待供应商出图的最长时间">
            <NumberField label="生图超时" value={s.imageTimeout} onCommit={(v) => save("imageTimeout", v)} {...minutes} />
          </Field>
      </Short>
    ),
    videoGen: (
      <Short>
        <Field label="请求超时" hint="供应商回应每次提交、查询和下载的最长时间；视频在两次请求之间生成">
          <NumberField label="视频请求超时" value={s.videoTimeout} onCommit={(v) => save("videoTimeout", v)} {...minutes} />
        </Field>
      </Short>
    ),
    vision:
      visionEfforts.length > 0 ? (
        <Short>
          <Field label="推理强度" hint="识图模型看图时的推理强度">
            <ChoiceField select label="识图推理强度" value={s.visionEffort} onChange={(v) => save("visionEffort", v)} choices={effortChoices(visionEfforts, s.visionEffort, s.visionEffortNow)} className="w-40" />
          </Field>
        </Short>
      ) : undefined,
  };
  return (
    <section className="flex flex-col gap-1.5">
      <SectionLabel>内置工具</SectionLabel>
      <List>
        {toolsOf(s).map((t) => {
          const value = s[t.key];
          const on = own[t.own] ?? false;
          // the search model off still searches with the search APIs
          const state = on ? { mark: "ok" as const, word: "可用" } : value === "off" && t.key !== "searcher" ? { mark: "off" as const, word: "已关闭" } : { mark: "warn" as const, word: "未配置" };
          const more = extra[t.key];
          const toggle = more ? () => setOpen((o) => (o === t.key ? null : t.key)) : undefined;
          return (
            <div key={t.key}>
              <ListRow
                icon={<span className="flex size-[22px] items-center justify-center text-muted-foreground"><t.icon className="size-4" /></span>}
                name={<span title={t.about}>{t.name}</span>}
                sub={<span className="font-mono">{t.tools}</span>}
                open={open === t.key}
                onOpen={toggle}
                end={
                  <>
                    <span className="flex w-14 items-center gap-1.5 text-xs text-muted-foreground max-sm:w-auto">
                      <StatusMark status={state.mark} />
                      <span className="max-sm:sr-only">{state.word}</span>
                    </span>
                    <ChoiceField select label={`${t.name}模型`} value={value} onChange={(v) => save(t.key, v)} choices={t.choices} className="w-60 max-w-none max-sm:w-36" />
                    {/* a row with nothing to open keeps the opener's room, so the selects line up */}
                    {!more && <span className="w-[11px]" aria-hidden />}
                  </>
                }
              />
              {open === t.key && more && <RowEditor>{more}</RowEditor>}
            </div>
          );
        })}
      </List>
    </section>
  );
}
