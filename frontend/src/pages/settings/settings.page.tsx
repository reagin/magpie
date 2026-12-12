import { toast } from "sonner";
import { setQuotaEvery } from "@/api/settings.api";
import { RegionError, RegionLoading } from "@/components/region-state";
import { ChoiceField, NumberField, SettingRow, SettingsSection, TextField, ToggleField } from "@/components/settings-form";
import type { Theme } from "@/api/appearance.api";
import { useLookSave, useSettingSave, useSettings, useSettingsChange } from "@/hooks/use-settings";
import { useAppearance } from "@/providers/appearance";
import { AccentPicker } from "./accent-picker";
import { SettingsSearch } from "@/components/settings-search";

const warmups = [{ value: "off", label: "关闭" }, { value: "week", label: "每周窗口" }, { value: "all", label: "每周与 5 小时" }];

export function SettingsPage() {
  const q = useSettings();
  const save = useSettingSave();
  const look = useAppearance();
  const saveLook = useLookSave();
  const quotaEvery = useSettingsChange<number>("保存额度读取间隔失败", (n) => setQuotaEvery(n).then((st) => { toast.success("已保存"); return st; }));
  if (q.isPending) return <RegionLoading />;
  if (q.isError) return <RegionError title="读取设置失败" error={q.error} />;
  const s = q.data;

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-4 pt-1 pb-6 *:shrink-0">
      <div className="flex min-h-8 items-center justify-end"><SettingsSearch /></div>
      <SettingsSection title="外观">
        <SettingRow label="外观" hint="登录页与管理页都按这里显示，所有浏览器一致">
          <ChoiceField label="外观" value={look.theme} onChange={(v) => saveLook({ theme: v as Theme })} choices={[{ value: "system", label: "跟随系统" }, { value: "light", label: "浅色" }, { value: "dark", label: "深色" }]} />
        </SettingRow>
        <SettingRow label="强调色" hint="按钮、链接与焦点的颜色；深浅两种主题会各自调整到清晰可读">
          <AccentPicker value={look.accent} onChange={(v) => saveLook({ accent: v })} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="网络">
        <SettingRow label="代理" htmlFor="proxy" sub="供应商请求与下载经由的代理；留空时使用环境里的代理">
          <TextField id="proxy" className="w-64" value={s.proxy} onCommit={(v) => save("proxy", v)} placeholder={s.proxyNow || "不使用代理"} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="用量与额度">
        <SettingRow label="货币" htmlFor="currency">
          <ChoiceField id="currency" label="货币" value={s.currency} onChange={(v) => save("currency", v)} choices={[{ value: "usd", label: "美元" }, { value: "cny", label: "人民币" }, { value: "provider", label: "按供应商" }]} />
        </SettingRow>
        <SettingRow label="时区" htmlFor="tz" sub="按天统计用量时使用，例如 Asia/Shanghai；留空时使用服务器的时区">
          <TextField id="tz" value={s.timeZone} onCommit={(v) => save("timeZone", v)} placeholder="服务器时区" />
        </SettingRow>
        <SettingRow label="每天起始时刻" hint="用量按天统计时一天从几点开始，凌晨的请求可以算作前一天">
          <ChoiceField label="每天起始时刻" value={String(s.dayStart ?? 0)} onChange={(v) => save("dayStart", Number(v))} choices={[0, 1, 2, 3, 4, 5, 6].map((h) => ({ value: String(h), label: `${h}:00` }))} />
        </SettingRow>
        <SettingRow label="后台读取额度" hint="定时读取各订阅与密钥的剩余额度">
          <ChoiceField label="后台读取额度" value={String(s.quotaEvery ?? 0)} onChange={(v) => quotaEvery.mutate(Number(v))} choices={[0, 5, 10, 15, 20, 30].map((n) => ({ value: String(n), label: n ? `每 ${n} 分钟` : "关闭" }))} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="请求记录">
        <SettingRow label="对话记录保留" htmlFor="keep-days" sub="0 为默认值，-1 为永久保留">
          <NumberField id="keep-days" min={-1} value={s.gatewayKeepDays} onCommit={(v) => save("gatewayKeepDays", v)} unit="天" />
        </SettingRow>
        <SettingRow label="对话记录占用上限" htmlFor="keep-mb" sub="0 为默认值，-1 为不限">
          <NumberField id="keep-mb" min={-1} value={s.gatewayKeepMB} onCommit={(v) => save("gatewayKeepMB", v)} unit="MiB" />
        </SettingRow>
        <SettingRow label="显示请求内容" sub="关闭后，网关不在内存中保留请求的文字与正文">
          <ToggleField label="显示请求内容" checked={!s.hideRequestText} onChange={(v) => save("hideRequestText", !v)} />
        </SettingRow>
      </SettingsSection>

      <SettingsSection title="回复">
        <SettingRow label="回复中的模型名" hint="回复里写明的模型：客户端请求的、路由组实际使用的成员，或供应商返回的">
          <ChoiceField label="回复中的模型名" value={s.replyModel} onChange={(v) => save("replyModel", v)} choices={[{ value: "", label: "请求的" }, { value: "member", label: "实际成员" }, { value: "vendor", label: "供应商返回的" }]} />
        </SettingRow>
        <SettingRow label="简洁输出" sub="请模型给出更短的最终回答，不改变模型和推理">
          <ToggleField label="简洁输出" checked={s.conciseOutput} onChange={(v) => save("conciseOutput", v)} />
        </SettingRow>
        <SettingRow label="循环检测" hint="回复反复输出同一段内容时结束它">
          <ToggleField label="循环检测" checked={!s.noLoopGuard} onChange={(v) => save("noLoopGuard", !v)} />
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

      <SettingsSection title="关于">
        <SettingRow label="版本"><span className="font-mono text-xs text-muted-foreground select-text">{s.version}</span></SettingRow>
        <SettingRow label="网关地址"><span className="font-mono text-xs text-muted-foreground select-text">{s.gateway}</span></SettingRow>
      </SettingsSection>
    </div>
  );
}
