import { toast } from "sonner";
import { setQuotaEvery, type SettingsState } from "@/api/settings.api";
import { ChoiceField, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { useSettingSave, useSettingsChange } from "@/hooks/use-settings";

const warmups = [{ value: "off", label: "关闭" }, { value: "week", label: "每周窗口" }, { value: "all", label: "每周与 5 小时" }];

// how the quotas of subscriptions and keys are read and started
export function QuotaSection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  const quotaEvery = useSettingsChange<number>("保存额度读取间隔失败", (n) => setQuotaEvery(n).then((st) => { toast.success("已保存"); return st; }));
  return (
    <>
      <SettingsSection>
        <SettingRow label="后台读取额度" hint="定时读取各订阅与密钥的剩余额度">
          <ChoiceField label="后台读取额度" value={String(s.quotaEvery ?? 0)} onChange={(v) => quotaEvery.mutate(Number(v))} choices={[0, 5, 10, 15, 20, 30].map((n) => ({ value: String(n), label: n ? `每 ${n} 分钟` : "关闭" }))} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="预热与签到">
        <SettingRow label="ChatGPT 额度预热" sub="窗口重置后立即发送一个很小的请求，让新窗口从那时开始计时">
          <ChoiceField label="ChatGPT 额度预热" value={s.codexWarmup || "off"} onChange={(v) => save("codexWarmup", v)} choices={warmups} />
        </SettingRow>
        <SettingRow label="Claude 额度预热">
          <ChoiceField label="Claude 额度预热" value={s.claudeWarmup || "off"} onChange={(v) => save("claudeWarmup", v)} choices={warmups} />
        </SettingRow>
        {s.workbuddy && (
          <SettingRow label="WorkBuddy 每日签到">
            <ToggleField label="WorkBuddy 每日签到" checked={s.workbuddyCheckin} onChange={(v) => save("workbuddyCheckin", v)} />
          </SettingRow>
        )}
        {s.trae && (
          <SettingRow label="Trae 每日签到">
            <ToggleField label="Trae 每日签到" checked={s.traeCheckin} onChange={(v) => save("traeCheckin", v)} />
          </SettingRow>
        )}
        {s.minimax && (
          <SettingRow label="MiniMax 每日签到">
            <ToggleField label="MiniMax 每日签到" checked={s.minimaxCheckin} onChange={(v) => save("minimaxCheckin", v)} />
          </SettingRow>
        )}
        {s.qoder && (
          <SettingRow label="Qoder 每日签到">
            <ToggleField label="Qoder 每日签到" checked={s.qoderCheckin} onChange={(v) => save("qoderCheckin", v)} />
          </SettingRow>
        )}
      </SettingsSection>
    </>
  );
}
