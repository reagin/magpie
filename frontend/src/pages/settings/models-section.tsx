import type { SettingsState } from "@/api/settings.api";
import { ChoiceField, modelChoices, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { useSettingSave } from "@/hooks/use-settings";

// the models magpie turns speech with, and what its replies say; web
// search, images, videos and image recognition are the MCP page's
// built-in tools
export function ModelsSection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  return (
    <>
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
