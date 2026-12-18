import type { SettingsState } from "@/api/settings.api";
import { SettingRow, SettingsSection } from "@/components/settings-form";
import { gatewayURL } from "@/utils/gateway-url";

// which magpie this is, and where its gateway answers
export function AboutSection({ s }: { s: SettingsState }) {
  return (
    <SettingsSection title="magpie">
        <SettingRow label="版本"><span className="font-mono text-xs text-muted-foreground select-text">{s.version}</span></SettingRow>
        <SettingRow label="网关地址"><span className="font-mono text-xs text-muted-foreground select-text">{gatewayURL(s.gateway)}</span></SettingRow>
    </SettingsSection>
  );
}
