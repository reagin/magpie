import type { SettingsState } from "@/api/settings.api";
import { ChoiceField, NumberField, SettingRow, SettingsSection, TimeZoneField, ToggleField } from "@/components/settings-form";
import { useSettingSave } from "@/hooks/use-settings";

// how usage is counted, and what the gateway keeps of its requests
export function UsageSection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  return (
    <>
      <SettingsSection title="统计">
        <SettingRow label="货币" htmlFor="currency">
          <ChoiceField id="currency" label="货币" value={s.currency} onChange={(v) => save("currency", v)} choices={[{ value: "usd", label: "美元" }, { value: "cny", label: "人民币" }, { value: "provider", label: "按供应商" }]} />
        </SettingRow>
        {s.currency === "provider" && (
          <SettingRow label="合计货币" hint="多家供应商的费用加在一起时（合计、按 Agent、图表）用哪种货币">
            <ChoiceField label="合计货币" value={s.totalCurrency || "usd"} onChange={(v) => save("totalCurrency", v)} choices={[{ value: "usd", label: "美元" }, { value: "cny", label: "人民币" }]} />
          </SettingRow>
        )}
        <SettingRow label="时区" htmlFor="tz" sub="用量按天统计、密钥每天与每月的限额都按它分日">
          <TimeZoneField id="tz" label="时区" value={s.timeZone ?? ""} onChange={(v) => save("timeZone", v)} server={s.systemZone} />
        </SettingRow>
        <SettingRow label="每天起始时刻" hint="用量按天统计时一天从几点开始，凌晨的请求可以算作前一天">
          <ChoiceField label="每天起始时刻" value={String(s.dayStart ?? 0)} onChange={(v) => save("dayStart", Number(v))} choices={[0, 1, 2, 3, 4, 5, 6].map((h) => ({ value: String(h), label: `${h}:00` }))} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="请求记录">
        <SettingRow label="对话记录保留" htmlFor="keep-days" sub="0 为默认值，-1 为永久保留">
          <NumberField id="keep-days" min={-1} value={s.gatewayKeepDays} onCommit={(v) => save("gatewayKeepDays", v)} unit="天" />
        </SettingRow>
        <SettingRow label="对话记录占用上限" htmlFor="keep-mb" sub="0 为默认值，-1 为不限">
          <NumberField id="keep-mb" min={-1} value={s.gatewayKeepMB} onCommit={(v) => save("gatewayKeepMB", v)} unit="MiB" />
        </SettingRow>
        <SettingRow label="显示请求内容" sub="打开后，网关在内存中保留请求与回复的文字，调用、路由和脱敏记录里可以查看">
          <ToggleField label="显示请求内容" checked={s.showRequestText} onChange={(v) => save("showRequestText", v)} />
        </SettingRow>
      </SettingsSection>
    </>
  );
}
