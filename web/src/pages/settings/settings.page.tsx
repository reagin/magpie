import { toast } from "sonner";
import { setQuotaEvery } from "@/api/settings.api";
import { RegionError, RegionLoading } from "@/components/region-state";
import { ChoiceField, NumberField, SaveBar, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { Input } from "@/components/ui/input";
import { useSettings, useSettingsChange, useSettingsDraft } from "@/hooks/use-settings";

const warmups = [{ value: "off", label: "关闭" }, { value: "week", label: "每周窗口" }, { value: "all", label: "每周与 5 小时窗口" }];

export function SettingsPage() {
  const q = useSettings();
  const d = useSettingsDraft(q.data);
  const quotaEvery = useSettingsChange<number>("保存额度读取间隔失败", (n) => setQuotaEvery(n).then((st) => { toast.success("已保存"); return st; }));
  if (q.isPending) return <RegionLoading />;
  if (q.isError) return <RegionError title="读取设置失败" error={q.error} />;
  const s = q.data;

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 sm:px-4">
      <div className="flex flex-col gap-5 pt-1 pb-4">
        <SettingsSection title="网络">
          <SettingRow label="代理" htmlFor="proxy" help="供应商请求与下载经由的代理，例如 http://127.0.0.1:7890 或 socks5://…；留空时使用系统代理。" changed={d.isChanged("proxy")}>
            <Input id="proxy" className="max-w-md font-mono" value={d.value("proxy") ?? ""} onChange={(e) => d.set("proxy", e.target.value)} placeholder={s.proxyNow || "不使用代理"} autoComplete="off" spellCheck={false} />
          </SettingRow>
        </SettingsSection>

        <SettingsSection title="用量与额度">
          <SettingRow label="货币" htmlFor="currency" changed={d.isChanged("currency")}>
            <ChoiceField id="currency" value={d.value("currency")} onChange={(v) => d.set("currency", v)} choices={[{ value: "usd", label: "美元" }, { value: "cny", label: "人民币" }, { value: "provider", label: "按供应商的计价货币" }]} />
          </SettingRow>
          <SettingRow label="时区" htmlFor="tz" help="按天统计用量时使用的时区，例如 Asia/Shanghai；留空时使用服务器的时区。" changed={d.isChanged("timeZone")}>
            <Input id="tz" className="w-56 font-mono" value={d.value("timeZone") ?? ""} onChange={(e) => d.set("timeZone", e.target.value)} placeholder="服务器时区" autoComplete="off" spellCheck={false} />
          </SettingRow>
          <SettingRow label="每天起始时刻" htmlFor="daystart" help="用量按天统计时一天从几点开始；凌晨的请求可以算作前一天。" changed={d.isChanged("dayStart")}>
            <ChoiceField id="daystart" value={String(d.value("dayStart") ?? 0)} onChange={(v) => d.set("dayStart", Number(v))} choices={[0, 1, 2, 3, 4, 5, 6].map((h) => ({ value: String(h), label: `${h}:00` }))} className="w-36" />
          </SettingRow>
          <SettingRow label="后台读取额度" htmlFor="quota-every" help="定时读取各订阅与密钥的剩余额度；关闭后只在打开用量页时读取。">
            <ChoiceField id="quota-every" value={String(s.quotaEvery ?? 0)} onChange={(v) => quotaEvery.mutate(Number(v))} choices={[0, 5, 10, 15, 20, 30].map((n) => ({ value: String(n), label: n ? `每 ${n} 分钟` : "关闭" }))} className="w-36" />
          </SettingRow>
        </SettingsSection>

        <SettingsSection title="请求记录">
          <SettingRow label="对话记录保留" htmlFor="keep-days" help="记录下的网关对话保留多少天；0 为默认值，-1 为永久保留。" changed={d.isChanged("gatewayKeepDays")}>
            <NumberField id="keep-days" min={-1} value={d.value("gatewayKeepDays")} onChange={(v) => d.set("gatewayKeepDays", v)} unit="天" />
          </SettingRow>
          <SettingRow label="对话记录占用上限" htmlFor="keep-mb" help="记录下的网关对话最多占用的磁盘空间；0 为默认值，-1 为不限。" changed={d.isChanged("gatewayKeepMB")}>
            <NumberField id="keep-mb" min={-1} value={d.value("gatewayKeepMB")} onChange={(v) => d.set("gatewayKeepMB", v)} unit="MiB" />
          </SettingRow>
          <SettingRow label="隐藏请求内容" htmlFor="hide-text" help="网关不在内存中保留请求的文字与正文，请求列表里也不显示。" changed={d.isChanged("hideRequestText")}>
            <ToggleField id="hide-text" label="隐藏请求内容" checked={d.value("hideRequestText")} onChange={(v) => d.set("hideRequestText", v)} />
          </SettingRow>
        </SettingsSection>

        <SettingsSection title="回复">
          <SettingRow label="回复中的模型名" htmlFor="reply-model" help="回复里写明的模型：客户端请求的、路由组实际使用的成员，或供应商返回的。" changed={d.isChanged("replyModel")}>
            <ChoiceField id="reply-model" value={d.value("replyModel")} onChange={(v) => d.set("replyModel", v)} choices={[{ value: "", label: "客户端请求的模型" }, { value: "member", label: "实际使用的成员" }, { value: "vendor", label: "供应商返回的模型" }]} />
          </SettingRow>
          <SettingRow label="简洁输出" htmlFor="concise" help="请求模型给出更短的最终回答。" changed={d.isChanged("conciseOutput")}>
            <ToggleField id="concise" label="简洁输出" checked={d.value("conciseOutput")} onChange={(v) => d.set("conciseOutput", v)} />
          </SettingRow>
          <SettingRow label="关闭循环检测" htmlFor="loop" help="不再拦截模型反复输出同一段内容的回复。" changed={d.isChanged("noLoopGuard")}>
            <ToggleField id="loop" label="关闭循环检测" checked={d.value("noLoopGuard")} onChange={(v) => d.set("noLoopGuard", v)} />
          </SettingRow>
        </SettingsSection>

        <SettingsSection title="路由组默认值">
          <SettingRow label="限流成员排到最后" htmlFor="sink" help="被限流但仍有额度的成员排到最后再试，而不是直接跳过。路由组自己设置了的以它为准。" changed={d.isChanged("groupSink")}>
            <ToggleField id="sink" label="限流成员排到最后" checked={d.value("groupSink")} onChange={(v) => d.set("groupSink", v)} />
          </SettingRow>
          <SettingRow label="首字超时" htmlFor="first-token" help="成员超过这个时间还没返回第一个字就换下一个；0 为一直等待。" changed={d.isChanged("groupFirstToken")}>
            <NumberField id="first-token" value={d.value("groupFirstToken")} onChange={(v) => d.set("groupFirstToken", v)} unit="秒" />
          </SettingRow>
          <SettingRow label="排队等待" htmlFor="patience" help="所有成员都忙时请求最多排队多久；0 为默认值，-1 为不排队。" changed={d.isChanged("groupPatience")}>
            <NumberField id="patience" min={-1} value={d.value("groupPatience")} onChange={(v) => d.set("groupPatience", v)} unit="秒" />
          </SettingRow>
        </SettingsSection>

        <SettingsSection title="预热与签到">
          <SettingRow label="ChatGPT 额度预热" htmlFor="codex-warm" help="上一个额度窗口重置后立即发送一个很小的请求，让新窗口从那时开始计时。" changed={d.isChanged("codexWarmup")}>
            <ChoiceField id="codex-warm" value={d.value("codexWarmup") || "off"} onChange={(v) => d.set("codexWarmup", v)} choices={warmups} className="w-36" />
          </SettingRow>
          <SettingRow label="Claude 额度预热" htmlFor="claude-warm" changed={d.isChanged("claudeWarmup")}>
            <ChoiceField id="claude-warm" value={d.value("claudeWarmup") || "off"} onChange={(v) => d.set("claudeWarmup", v)} choices={warmups} className="w-36" />
          </SettingRow>
          {s.workbuddy && (
            <SettingRow label="WorkBuddy 每日签到" htmlFor="wb" changed={d.isChanged("workbuddyCheckin")}>
              <ToggleField id="wb" label="WorkBuddy 每日签到" checked={d.value("workbuddyCheckin")} onChange={(v) => d.set("workbuddyCheckin", v)} />
            </SettingRow>
          )}
          {s.trae && (
            <SettingRow label="Trae 每日签到" htmlFor="trae" changed={d.isChanged("traeCheckin")}>
              <ToggleField id="trae" label="Trae 每日签到" checked={d.value("traeCheckin")} onChange={(v) => d.set("traeCheckin", v)} />
            </SettingRow>
          )}
          {s.minimax && (
            <SettingRow label="MiniMax 每日签到" htmlFor="mm" changed={d.isChanged("minimaxCheckin")}>
              <ToggleField id="mm" label="MiniMax 每日签到" checked={d.value("minimaxCheckin")} onChange={(v) => d.set("minimaxCheckin", v)} />
            </SettingRow>
          )}
          {s.qoder && (
            <SettingRow label="Qoder 每日签到" htmlFor="qoder" changed={d.isChanged("qoderCheckin")}>
              <ToggleField id="qoder" label="Qoder 每日签到" checked={d.value("qoderCheckin")} onChange={(v) => d.set("qoderCheckin", v)} />
            </SettingRow>
          )}
        </SettingsSection>

        <SettingsSection title="关于">
          <SettingRow label="版本">
            <span className="font-mono text-xs text-muted-foreground select-text">{s.version}</span>
          </SettingRow>
          <SettingRow label="网关地址">
            <span className="font-mono text-xs text-muted-foreground select-text">{s.gateway}</span>
          </SettingRow>
        </SettingsSection>
      </div>
      <SaveBar changed={d.changed} saving={d.saving} onDiscard={d.discard} onSave={d.save} />
    </div>
  );
}
