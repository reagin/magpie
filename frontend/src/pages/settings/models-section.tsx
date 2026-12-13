import type { ModelRef } from "@/api/groups.api";
import type { SettingsState } from "@/api/settings.api";
import { ChoiceField, SettingRow, SettingsSection, ToggleField, type Choice } from "@/components/settings-form";
import { useSettingSave } from "@/hooks/use-settings";
import { SearchAPIs } from "./search-apis";

// the choices of a model a tool runs on: magpie's own pick, off where the
// tool can be, then every model that can do it
function modelChoices(models: ModelRef[], auto: string | undefined, off = true): Choice[] {
  const out: Choice[] = [{ value: "", label: auto ? `自动（${auto}）` : "自动" }];
  if (off) out.push({ value: "off", label: "关闭" });
  for (const m of models) out.push({ value: m.id, label: m.providerName ? `${m.name} · ${m.providerName}` : m.name });
  return out;
}

// the models magpie hands what a model can't do itself to, and what its
// replies say
export function ModelsSection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  return (
    <>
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

      <SettingsSection title="回复">
        <SettingRow label="回复中的模型名" hint="回复里写明的模型：客户端请求的、路由组实际使用的成员，或供应商返回的">
          <ChoiceField label="回复中的模型名" value={s.replyModel} onChange={(v) => save("replyModel", v)} choices={[{ value: "", label: "请求的" }, { value: "member", label: "实际成员" }, { value: "vendor", label: "供应商返回的" }]} />
        </SettingRow>
        <SettingRow label="简洁输出" sub="请模型给出更短的最终回答，不改变模型和推理">
          <ToggleField label="简洁输出" checked={s.conciseOutput} onChange={(v) => save("conciseOutput", v)} />
        </SettingRow>
        <SettingRow label="循环检测" hint="回复反复输出同一段内容时结束它">
          <ToggleField label="循环检测" checked={!s.noLoopGuard} onChange={(v) => save("noLoopGuard", !v)} />
        </SettingRow>
      </SettingsSection>
    </>
  );
}
