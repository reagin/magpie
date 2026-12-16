import type { SettingsState } from "@/api/settings.api";
import { SettingRow, SettingsSection } from "@/components/settings-form";

// which magpie this is, and where its gateway answers
export function AboutSection({ s }: { s: SettingsState }) {
  return (
    <SettingsSection title="magpie">
        <SettingRow label="版本"><span className="font-mono text-xs text-muted-foreground select-text">{s.version}</span></SettingRow>
        <SettingRow label="网关地址"><span className="font-mono text-xs text-muted-foreground select-text">{s.gateway}</span></SettingRow>
    </SettingsSection>
  );
}
