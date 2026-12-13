import { setBareIDs, type SettingsState } from "@/api/settings.api";
import { ChoiceField, SettingRow, SettingsSection, TextField } from "@/components/settings-form";
import { useSettingSave, useSettingsChange } from "@/hooks/use-settings";

// how the gateway reaches providers, and how it names its models to
// clients
export function NetworkSection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  const bare = useSettingsChange<string>("保存模型 ID 设置失败", (v) => setBareIDs(v !== "off", v === "only"));
  return (
    <SettingsSection>
      <SettingRow label="代理" htmlFor="proxy" sub="供应商请求与下载经由的代理；留空时使用环境里的代理">
        <TextField id="proxy" className="w-64" value={s.proxy} onCommit={(v) => save("proxy", v)} placeholder={s.proxyNow || "不使用代理"} />
      </SettingRow>
      <SettingRow label="不带供应商的模型 ID" sub="模型列表也以模型自己的 ID 列出，如 openai/gpt-5 旁的 gpt-5；多家都有的按供应商的顺序发送，选「仅此」只列这种">
        <ChoiceField
          label="不带供应商的模型 ID"
          value={s.bareModelIDs ? (s.bareModelIDsOnly ? "only" : "on") : "off"}
          onChange={(v) => bare.mutate(v)}
          choices={[{ value: "off", label: "关闭" }, { value: "on", label: "开启" }, { value: "only", label: "仅此" }]}
        />
      </SettingRow>
    </SettingsSection>
  );
}
