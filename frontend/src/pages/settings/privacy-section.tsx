import { useState } from "react";
import { importMasking, setRedactAllow, type SettingsState } from "@/api/settings.api";
import { CopyButton } from "@/components/copy-button";
import { LinesField, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { Button } from "@/components/ui/button";
import { useSettingSave, useSettingsChange } from "@/hooks/use-settings";
import { ImportMaskingDialog } from "./import-masking-dialog";
import { LocalModel } from "./local-model";
import { MaskActions } from "./mask-actions";
import { MaskingRules } from "./masking-rules";

// what is masked before a request leaves for its provider: what is
// looked for, by the rules and the local model, the user's own words and
// rules, what is done with a value found, what is never masked, and all
// of it as one text to take to another magpie
export function PrivacySection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  const allow = useSettingsChange<string[]>("保存不脱敏的值失败", setRedactAllow);
  const [importing, setImporting] = useState(false);

  return (
    <>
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

      <LocalModel s={s} />

      <SettingsSection title="自定义词">
        <SettingRow stack label="词语" htmlFor="words" sub="每行一个，出现时以占位符发送；离开输入框时保存">
          <LinesField id="words" value={s.redactWords} onCommit={(v) => save("redactWords", v)} placeholder={"项目代号\n客户名称"} />
        </SettingRow>
        <SettingRow label="不区分大小写">
          <ToggleField label="不区分大小写" checked={s.redactWordsAnyCase} onChange={(v) => save("redactWordsAnyCase", v)} />
        </SettingRow>
        <SettingRow label="只匹配完整的词" sub="关闭时，词语出现在更长的词里也会被替换">
          <ToggleField label="只匹配完整的词" checked={s.redactWordsWhole} onChange={(v) => save("redactWordsWhole", v)} />
        </SettingRow>
      </SettingsSection>

      <MaskingRules rules={s.redactRules ?? []} />

      <MaskActions s={s} />

      <SettingsSection title="例外与迁移">
        <SettingRow stack label="从不脱敏" htmlFor="allow" sub="每行一个值，整段相同即按原样发送，不分大小写">
          <LinesField id="allow" value={s.redactAllow} onCommit={(v) => allow.mutate(v)} placeholder={"团队邮箱\n测试密钥"} />
        </SettingRow>
        <SettingRow label="全部脱敏设置" sub="复制到另一个 magpie 导入，两边按同样的设置脱敏">
          <CopyButton text={s.maskingSet} label="复制全部脱敏设置">复制</CopyButton>
          <Button variant="ghost" onClick={() => setImporting(true)}>导入…</Button>
        </SettingRow>
      </SettingsSection>
      <ImportMaskingDialog open={importing} onOpenChange={setImporting} onImport={importMasking} />
    </>
  );
}
