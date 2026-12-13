import { useState } from "react";
import { Clapperboard, Globe, Image as ImageIcon, ScanEye, type LucideIcon } from "lucide-react";
import type { ModelRef } from "@/api/groups.api";
import type { SettingsState } from "@/api/settings.api";
import { List, ListRow, ListSkeleton, RowEditor, SectionLabel } from "@/components/list";
import { ChoiceField, modelChoices, type Choice } from "@/components/settings-form";
import { StatusMark } from "@/components/status-mark";
import { useSettingSave, useSettings } from "@/hooks/use-settings";
import { SearchAPIs } from "./search-apis";

type Key = "searcher" | "imageGen" | "videoGen" | "vision";

// Tool is one of magpie's own tools as its row shows it: the setting its
// model is picked with, the tools it gives agents, and which of them says
// whether it is listed now (MCPState.own)
type Tool = { key: Key; name: string; icon: LucideIcon; tools: string; own: string; about: string; choices: Choice[] };

function toolsOf(s: SettingsState): Tool[] {
  const models = (m: ModelRef[], auto?: string) => modelChoices(m, auto);
  return [
    {
      key: "searcher",
      name: "网页搜索",
      icon: Globe,
      tools: "web_search · web_fetch",
      own: "web_search",
      about: "用搜索模型或搜索 API 联网搜索；不会联网搜索的模型收到搜索请求时，也交给它代为搜索",
      // off here is no search model, the search APIs alone
      choices: models(s.searchChoices.flatMap((c) => c.models), s.searchAuto).map((c) => (c.value === "off" ? { ...c, label: "只用搜索 API" } : c)),
    },
    { key: "imageGen", name: "生图", icon: ImageIcon, tools: "generate_image", own: "generate_image", about: "按提示词生成或修改图片", choices: models(s.imageGenModels, s.imageGenAuto) },
    { key: "videoGen", name: "视频", icon: Clapperboard, tools: "generate_video", own: "generate_video", about: "按提示词生成短视频，可从一张图片开始", choices: models(s.videoGenModels, s.videoGenAuto) },
    { key: "vision", name: "识图", icon: ScanEye, tools: "analyze_image", own: "analyze_image", about: "看图并用文字回答；不支持图片的模型收到图片时，也先由它描述图片内容", choices: models(s.visionModels, s.visionAuto) },
  ];
}

// a setting under a tool's row, opened: its name in a column, its control
function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid items-center gap-1.5 sm:grid-cols-[88px_1fr] sm:gap-3">
      <span className="text-xs text-muted-foreground">{label}</span>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

// BuiltinTools are magpie's own tools the router gives beside the servers:
// web search, image and video generation, image recognition. Each row is
// its tools, whether they are listed now, and the model it runs on, picked
// in place; web search opens to what it tries first and its search APIs,
// image generation to its resolution. A tool with no model, or turned off,
// isn't listed to agents.
export function BuiltinTools({ own }: { own: Record<string, boolean> }) {
  const q = useSettings();
  const save = useSettingSave();
  const [open, setOpen] = useState<Key | null>(null);
  if (!q.data) return <ListSkeleton rows={4} />;
  const s = q.data;
  const extra: Partial<Record<Key, React.ReactNode>> = {
    searcher: (
      <>
        <Field label="优先使用">
          <ChoiceField label="优先使用" value={s.searchFirst} onChange={(v) => save("searchFirst", v)} choices={[{ value: "", label: "默认" }, { value: "model", label: "搜索模型" }, { value: "api", label: "搜索 API" }]} />
        </Field>
        <SearchAPIs apis={s.searchAPIs} vendors={s.searchVendors} />
      </>
    ),
    imageGen: (
      <Field label="图片分辨率">
        <ChoiceField label="图片分辨率" value={s.imageResolution} onChange={(v) => save("imageResolution", v)} choices={[{ value: "", label: "默认" }, { value: "1K", label: "1K" }, { value: "2K", label: "2K" }, { value: "4K", label: "4K" }]} />
      </Field>
    ),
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
                    <span className="flex w-14 items-center gap-1.5 text-xs text-muted-foreground max-sm:w-auto" title={on ? "已列给 Agent" : "未列给 Agent"}>
                      <StatusMark status={state.mark} />
                      <span className="max-sm:sr-only">{state.word}</span>
                    </span>
                    <ChoiceField select label={`${t.name}模型`} value={value} onChange={(v) => save(t.key, v)} choices={t.choices} className="w-60 max-w-none max-sm:w-36" />
                    {/* a row with nothing to open keeps the opener's room, so the selects line up */}
                    {!more && <span className="w-[11px]" aria-hidden />}
                  </>
                }
              />
              {open === t.key && more && <RowEditor className="border-t border-hairline">{more}</RowEditor>}
            </div>
          );
        })}
      </List>
    </section>
  );
}
