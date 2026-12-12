import type { ModelRef } from "@/api/groups.api";
import { RegionError, RegionLoading } from "@/components/region-state";
import { ChoiceField, SettingRow, SettingsSection, type Choice } from "@/components/settings-form";
import { useSettingSave, useSettings } from "@/hooks/use-settings";
import { SearchAPIs } from "./search-apis";
import { SettingsSearch } from "@/components/settings-search";

// the choices of a model a tool runs on: magpie's own pick, off where the
// tool can be, then every model that can do it
function modelChoices(models: ModelRef[], auto: string | undefined, off = true): Choice[] {
  const out: Choice[] = [{ value: "", label: auto ? `自动（${auto}）` : "自动" }];
  if (off) out.push({ value: "off", label: "关闭" });
  for (const m of models) out.push({ value: m.id, label: m.providerName ? `${m.name} · ${m.providerName}` : m.name });
  return out;
}

export function SettingsModelsPage() {
  const q = useSettings();
  const save = useSettingSave();
  if (q.isPending) return <RegionLoading />;
  if (q.isError) return <RegionError title="读取模型设置失败" error={q.error} />;
  const s = q.data;

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-4 pt-1 pb-6 *:shrink-0">
      <div className="flex min-h-8 items-center justify-end"><SettingsSearch /></div>
      <SettingsSection title="网页搜索">
        <SettingRow label="搜索模型" sub="不会联网搜索的模型收到搜索请求时，交给它代为搜索">
          <ChoiceField label="搜索模型" value={s.searcher} onChange={(v) => save("searcher", v)} choices={modelChoices(s.searchChoices.flatMap((c) => c.models), s.searchAuto)} />
        </SettingRow>
        <SettingRow label="优先使用" sub="搜索模型与搜索 API 都可用时先用哪一个">
          <ChoiceField label="优先使用" value={s.searchFirst} onChange={(v) => save("searchFirst", v)} choices={[{ value: "", label: "默认" }, { value: "model", label: "搜索模型" }, { value: "api", label: "搜索 API" }]} />
        </SettingRow>
      </SettingsSection>
      <SearchAPIs apis={s.searchAPIs} vendors={s.searchVendors} />

      <SettingsSection title="识图">
        <SettingRow label="识图模型" sub="不支持图片的模型收到图片时，先由它描述图片内容">
          <ChoiceField label="识图模型" value={s.vision} onChange={(v) => save("vision", v)} choices={modelChoices(s.visionModels, s.visionAuto)} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="图片与视频">
        <SettingRow label="生图模型">
          <ChoiceField label="生图模型" value={s.imageGen} onChange={(v) => save("imageGen", v)} choices={modelChoices(s.imageGenModels, s.imageGenAuto)} />
        </SettingRow>
        <SettingRow label="图片分辨率">
          <ChoiceField label="图片分辨率" value={s.imageResolution} onChange={(v) => save("imageResolution", v)} choices={[{ value: "", label: "默认" }, { value: "1K", label: "1K" }, { value: "2K", label: "2K" }, { value: "4K", label: "4K" }]} />
        </SettingRow>
        <SettingRow label="视频模型">
          <ChoiceField label="视频模型" value={s.videoGen} onChange={(v) => save("videoGen", v)} choices={modelChoices(s.videoGenModels, s.videoGenAuto, false)} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="语音">
        <SettingRow label="语音转文字">
          <ChoiceField label="语音转文字" value={s.speechToText} onChange={(v) => save("speechToText", v)} choices={modelChoices(s.speechToTextModels, s.speechToTextAuto)} />
        </SettingRow>
        <SettingRow label="文字转语音">
          <ChoiceField label="文字转语音" value={s.textToSpeech} onChange={(v) => save("textToSpeech", v)} choices={modelChoices(s.textToSpeechModels, s.textToSpeechAuto)} />
        </SettingRow>
      </SettingsSection>
    </div>
  );
}
