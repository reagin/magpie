import type { SettingsState } from "@/api/settings.api";
import { SettingRow, SettingsSection, TextField } from "@/components/settings-form";
import { useSettingSave } from "@/hooks/use-settings";

// how the gateway reaches providers
export function NetworkSection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  return (
    <SettingsSection>
        <SettingRow label="代理" htmlFor="proxy" sub="供应商请求与下载经由的代理；留空时使用环境里的代理">
          <TextField id="proxy" className="w-64" value={s.proxy} onCommit={(v) => save("proxy", v)} placeholder={s.proxyNow || "不使用代理"} />
        </SettingRow>
    </SettingsSection>
  );
}
