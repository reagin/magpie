import type { ModelRef } from "@/api/groups.api";
import { RegionError, RegionLoading } from "@/components/region-state";
import { ChoiceField, SaveBar, SettingRow, SettingsSection, type Choice } from "@/components/settings-form";
import { useSettings, useSettingsDraft } from "@/hooks/use-settings";
import { SearchAPIs } from "./search-apis";

// the choices of a model a tool runs on: magpie's own pick, off where the
// tool can be, then every model that can do it
function modelChoices(models: ModelRef[], auto: string | undefined, off = true): Choice[] {
  const out: Choice[] = [{ value: "", label: auto ? `自动（${auto}）` : "自动" }];
  if (off) out.push({ value: "off", label: "关闭" });
  for (const m of models) out.push({ value: m.id, label: m.providerName ? `${m.name} · ${m.providerName}` : m.name });
  return out;
}

export function ToolsPage() {
  const q = useSettings();
  const d = useSettingsDraft(q.data);
  if (q.isPending) return <RegionLoading />;
  if (q.isError) return <RegionError title="读取工具设置失败" error={q.error} />;
  const s = q.data;
  const searchModels = s.searchChoices.flatMap((c) => c.models);

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 sm:px-4">
      <div className="flex flex-col gap-5 pt-1 pb-4">
        <SettingsSection title="网页搜索">
          <SettingRow label="搜索模型" htmlFor="searcher" help="不会联网搜索的模型收到搜索请求时，交给这个模型代为搜索。" changed={d.isChanged("searcher")}>
            <ChoiceField id="searcher" className="w-full max-w-md" value={d.value("searcher")} onChange={(v) => d.set("searcher", v)} choices={modelChoices(searchModels, s.searchAuto)} />
          </SettingRow>
          <SettingRow label="优先使用" htmlFor="search-first" help="搜索模型与搜索 API 都可用时先用哪一个。" changed={d.isChanged("searchFirst")}>
            <ChoiceField id="search-first" value={d.value("searchFirst")} onChange={(v) => d.set("searchFirst", v)} choices={[{ value: "", label: "默认" }, { value: "model", label: "搜索模型" }, { value: "api", label: "搜索 API" }]} className="w-36" />
          </SettingRow>
        </SettingsSection>
        <SearchAPIs apis={s.searchAPIs} vendors={s.searchVendors} />

        <SettingsSection title="识图">
          <SettingRow label="识图模型" htmlFor="vision" help="不支持图片的模型收到图片时，先由这个模型描述图片内容。" changed={d.isChanged("vision")}>
            <ChoiceField id="vision" className="w-full max-w-md" value={d.value("vision")} onChange={(v) => d.set("vision", v)} choices={modelChoices(s.visionModels, s.visionAuto)} />
          </SettingRow>
        </SettingsSection>

        <SettingsSection title="图片与视频生成">
          <SettingRow label="生图模型" htmlFor="image-gen" changed={d.isChanged("imageGen")}>
            <ChoiceField id="image-gen" className="w-full max-w-md" value={d.value("imageGen")} onChange={(v) => d.set("imageGen", v)} choices={modelChoices(s.imageGenModels, s.imageGenAuto)} />
          </SettingRow>
          <SettingRow label="图片分辨率" htmlFor="image-res" changed={d.isChanged("imageResolution")}>
            <ChoiceField id="image-res" value={d.value("imageResolution")} onChange={(v) => d.set("imageResolution", v)} choices={[{ value: "", label: "默认" }, { value: "1K", label: "1K" }, { value: "2K", label: "2K" }, { value: "4K", label: "4K" }]} className="w-36" />
          </SettingRow>
          <SettingRow label="视频模型" htmlFor="video-gen" changed={d.isChanged("videoGen")}>
            <ChoiceField id="video-gen" className="w-full max-w-md" value={d.value("videoGen")} onChange={(v) => d.set("videoGen", v)} choices={modelChoices(s.videoGenModels, s.videoGenAuto, false)} />
          </SettingRow>
        </SettingsSection>

        <SettingsSection title="语音">
          <SettingRow label="语音转文字" htmlFor="stt" changed={d.isChanged("speechToText")}>
            <ChoiceField id="stt" className="w-full max-w-md" value={d.value("speechToText")} onChange={(v) => d.set("speechToText", v)} choices={modelChoices(s.speechToTextModels, s.speechToTextAuto)} />
          </SettingRow>
          <SettingRow label="文字转语音" htmlFor="tts" changed={d.isChanged("textToSpeech")}>
            <ChoiceField id="tts" className="w-full max-w-md" value={d.value("textToSpeech")} onChange={(v) => d.set("textToSpeech", v)} choices={modelChoices(s.textToSpeechModels, s.textToSpeechAuto)} />
          </SettingRow>
        </SettingsSection>
      </div>
      <SaveBar changed={d.changed} saving={d.saving} onDiscard={d.discard} onSave={d.save} />
    </div>
  );
}
