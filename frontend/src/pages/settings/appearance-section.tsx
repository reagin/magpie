import type { Theme } from "@/api/appearance.api";
import { ChoiceField, SettingRow, SettingsSection } from "@/components/settings-form";
import { useLookSave } from "@/hooks/use-settings";
import { useAppearance } from "@/providers/appearance";
import { AccentPicker } from "./accent-picker";

// how the page looks, the same in every browser
export function AppearanceSection() {
  const look = useAppearance();
  const saveLook = useLookSave();
  return (
    <SettingsSection>
        <SettingRow label="外观" hint="登录页与管理页都按这里显示，所有浏览器一致">
          <ChoiceField label="外观" value={look.theme} onChange={(v) => saveLook({ theme: v as Theme })} choices={[{ value: "system", label: "跟随系统" }, { value: "light", label: "浅色" }, { value: "dark", label: "深色" }]} />
        </SettingRow>
        <SettingRow label="强调色" hint="按钮、链接与焦点的颜色；深浅两种主题会各自调整到清晰可读">
          <AccentPicker value={look.accent} onChange={(v) => saveLook({ accent: v })} />
        </SettingRow>
    </SettingsSection>
  );
}
