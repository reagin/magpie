import { setBareIDs, setDisabledModels, type SettingsState } from "@/api/settings.api";
import { ChoiceField, LinesField, modelChoices, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { useSettingSave, useSettingsChange } from "@/hooks/use-settings";

// the models magpie turns speech with, what its replies say, where a
// request goes when its own way fails and how the models are named to
// clients; web search, images, videos and
// image recognition are the MCP page's built-in tools
export function ModelsSection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  const disabled = useSettingsChange<string[]>("保存停用的模型失败", setDisabledModels);
  const bare = useSettingsChange<string>("保存模型 ID 设置失败", (v) => setBareIDs(v !== "off", v === "only"));
  const heldAfter = Math.max(-1, Math.min(s.keepHeldAfter ?? 0, 3600));
  const heldChoices = [
    { value: "0", label: "3 秒（默认）" }, { value: "10", label: "10 秒" },
    { value: "30", label: "30 秒" }, { value: "-1", label: "从不" },
  ];
  if (!heldChoices.some((choice) => Number(choice.value) === heldAfter)) {
    heldChoices.push({ value: String(heldAfter), label: `${heldAfter} 秒` });
  }
  return (
    <>
      <SettingsSection title="语音">
        <SettingRow label="语音转文字" sub="请求没写模型时，用哪个模型把语音转成文字">
          <ChoiceField label="语音转文字" value={s.speechToText} onChange={(v) => save("speechToText", v)} choices={modelChoices(s.speechToTextModels, s.speechToTextAuto)} />
        </SettingRow>
        <SettingRow label="文字转语音" sub="请求没写模型时，用哪个模型朗读文字">
          <ChoiceField label="文字转语音" value={s.textToSpeech} onChange={(v) => save("textToSpeech", v)} choices={modelChoices(s.textToSpeechModels, s.textToSpeechAuto)} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="回复">
        <SettingRow label="回复中的模型名" sub="回复里写明的是哪个模型" hint="客户端请求的、路由组实际使用的成员，或供应商返回的">
          <ChoiceField label="回复中的模型名" value={s.replyModel} onChange={(v) => save("replyModel", v)} choices={[{ value: "", label: "请求的" }, { value: "member", label: "实际成员" }, { value: "vendor", label: "供应商返回的" }]} />
        </SettingRow>
        <SettingRow label="简洁输出" sub="请模型给出更短的最终回答，不改变模型和推理">
          <ToggleField label="简洁输出" checked={s.conciseOutput} onChange={(v) => save("conciseOutput", v)} />
        </SettingRow>
        <SettingRow label="循环检测" sub="回复反复输出同一段内容时结束它">
          <ToggleField label="循环检测" checked={!s.noLoopGuard} onChange={(v) => save("noLoopGuard", !v)} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="路由">
        <SettingRow stack label="备用模型" htmlFor="fallback" sub="每行一个模型 ID 或路由组 ID（group/…），排在各供应商自己的备用之后">
          <LinesField id="fallback" value={s.fallback} onCommit={(v) => save("fallback", v)} placeholder={"deepseek/deepseek-v4\ngroup/my-group"} />
        </SettingRow>
        <SettingRow label="被拒答后再问" sub="安全过滤在回答前拒绝时，再换几个账号或成员去问" hint="供应商的安全过滤在回答前拒绝时，再换几个账号或路由组成员去问；不再问则把拒答直接交回客户端">
          <ChoiceField
            label="被拒答后再问"
            value={s.refusalRetries == null ? "all" : String(s.refusalRetries)}
            onChange={(v) => save("refusalRetries", v === "all" ? null : Number(v))}
            choices={[{ value: "0", label: "不再问" }, { value: "1", label: "1 次" }, { value: "2", label: "2 次" }, { value: "3", label: "3 次" }, { value: "all", label: "全部" }]}
          />
        </SettingRow>
        <SettingRow label="告诉客户端的最长等待" sub="账号都在休息时，告诉客户端多久后再试" hint="所有账号都因限额休息时，告诉客户端多久后再试；短一些，自带备用模型的客户端能更快换过去。账号休息的时长不变">
          <ChoiceField
            label="告诉客户端的最长等待"
            value={s.retryAfterCap == null ? "" : String(s.retryAfterCap)}
            onChange={(v) => save("retryAfterCap", v ? Number(v) : null)}
            choices={[{ value: "60", label: "1 分钟" }, { value: "300", label: "5 分钟" }, { value: "900", label: "15 分钟" }, { value: "", label: "不限制" }]}
          />
        </SettingRow>
        <SettingRow label="流式保活等待" sub="流式请求在排队或切换时，等多久再向客户端发送保活" hint="保活开始后，错误会通过流式事件返回。选「从不」可让客户端在回复开始前通过 HTTP 状态码收到错误">
          <ChoiceField label="流式保活等待" value={String(heldAfter)} onChange={(v) => save("keepHeldAfter", Number(v) || null)} choices={heldChoices} />
        </SettingRow>
        <SettingRow label="意图判断超时" sub="路由组判断这一轮的意图最多等多久" hint="路由组的意图判断模型判断这一轮属于哪种意图可用的时间，超过则不等它直接发出">
          <ChoiceField label="意图判断超时" value={String(s.classifyTimeout || 15)} onChange={(v) => save("classifyTimeout", Number(v))} choices={[8, 15, 30, 60].map((n) => ({ value: String(n), label: `${n} 秒` }))} />
        </SettingRow>
        <SettingRow label="不带供应商的模型 ID" sub="模型列表也以模型自己的 ID 列出，如 openai/gpt-5 旁的 gpt-5；多家都有的按供应商的顺序发送，选「仅此」只列这种">
          <ChoiceField
            label="不带供应商的模型 ID"
            value={s.bareModelIDs ? (s.bareModelIDsOnly ? "only" : "on") : "off"}
            onChange={(v) => bare.mutate(v)}
            choices={[{ value: "off", label: "关闭" }, { value: "on", label: "开启" }, { value: "only", label: "仅此" }]}
          />
        </SettingRow>
        <SettingRow stack label="停用的模型" htmlFor="disabled-models" sub="每行一个模型 ID 或通配符；经过网关的请求一律拒绝，也不再列出">
          <LinesField id="disabled-models" value={s.disabledModels} onCommit={(v) => disabled.mutate(v)} placeholder={"openai/gpt-4*\nanthropic/claude-3-*"} />
        </SettingRow>
      </SettingsSection>
    </>
  );
}
