import { RegionError, RegionLoading } from "@/components/region-state";
import { SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { Textarea } from "@/components/ui/textarea";
import { useSettingSave, useSettings } from "@/hooks/use-settings";
import { MaskingRules } from "./masking-rules";
import { SettingsSearch } from "@/components/settings-search";

export function SettingsPrivacyPage() {
  const q = useSettings();
  const save = useSettingSave();
  if (q.isPending) return <RegionLoading />;
  if (q.isError) return <RegionError title="读取隐私设置失败" error={q.error} />;
  const s = q.data;
  const words = (s.redactWords ?? []).join("\n");

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-4 pt-1 pb-6 *:shrink-0">
      <div className="flex min-h-8 items-center justify-end"><SettingsSearch /></div>
      <SettingsSection title="发送前脱敏">
        <SettingRow label="密钥与凭证" sub="请求里的 API 密钥、私钥、令牌和密码以占位符发给供应商，回复中再换回原值">
          <ToggleField label="密钥与凭证" checked={s.redact} onChange={(v) => save("redact", v)} />
        </SettingRow>
        <SettingRow label="保持密钥格式" sub="密钥替换成同样格式的假密钥，而不是占位符">
          <ToggleField label="保持密钥格式" checked={s.redactShape} onChange={(v) => save("redactShape", v)} />
        </SettingRow>
        <SettingRow label="个人信息" sub="邮箱、手机号、身份证号与银行卡号同样以占位符发送">
          <ToggleField label="个人信息" checked={s.redactPersonal} onChange={(v) => save("redactPersonal", v)} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="自定义词">
        <SettingRow label="词语" htmlFor="words" sub="每行一个，出现时以占位符发送；离开输入框时保存" className="items-start">
          <Textarea
            id="words"
            key={words}
            className="min-h-24 w-72 max-w-full font-mono"
            defaultValue={words}
            onBlur={(e) => {
              const next = e.target.value.split("\n").map((w) => w.trim()).filter(Boolean);
              if (next.join("\n") !== words) save("redactWords", next);
            }}
            spellCheck={false}
          />
        </SettingRow>
        <SettingRow label="不区分大小写">
          <ToggleField label="不区分大小写" checked={s.redactWordsAnyCase} onChange={(v) => save("redactWordsAnyCase", v)} />
        </SettingRow>
        <SettingRow label="只匹配完整的词" sub="关闭时，词语出现在更长的词里也会被替换">
          <ToggleField label="只匹配完整的词" checked={s.redactWordsWhole} onChange={(v) => save("redactWordsWhole", v)} />
        </SettingRow>
      </SettingsSection>

      <MaskingRules rules={s.redactRules ?? []} />
    </div>
  );
}
