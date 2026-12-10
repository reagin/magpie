import { useQuery } from "@tanstack/react-query";
import { getMaskingSummary, maskingSummaryKey } from "@/api/masking.api";
import { RegionError, RegionLoading } from "@/components/region-state";
import { SaveBar, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { Textarea } from "@/components/ui/textarea";
import { useSettings, useSettingsDraft } from "@/hooks/use-settings";
import { formatInt } from "@/utils/format";
import { MaskingRules } from "./masking-rules";

function Readout({ label, value }: { label: string; value: number | undefined }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-xl font-semibold tabular-nums">{value === undefined ? "—" : formatInt(value)}</span>
      <span className="text-xs text-muted-foreground">{label}</span>
    </div>
  );
}

export function MaskingPage() {
  const q = useSettings();
  const d = useSettingsDraft(q.data);
  const summary = useQuery({ queryKey: maskingSummaryKey, queryFn: ({ signal }) => getMaskingSummary(signal), refetchInterval: 30_000 });
  if (q.isPending) return <RegionLoading />;
  if (q.isError) return <RegionError title="读取脱敏设置失败" error={q.error} />;
  const words = d.value("redactWords") ?? [];

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 sm:px-4">
      <div className="flex flex-col gap-5 pt-1 pb-4">
        <section className="grid grid-cols-3 gap-4 rounded-lg border bg-card p-4">
          <Readout label="今日脱敏的请求" value={summary.data?.requests} />
          <Readout label="替换的值" value={summary.data?.n} />
          <Readout label="不同的值" value={summary.data?.distinct} />
        </section>

        <SettingsSection title="发送前脱敏">
          <SettingRow label="密钥与凭证" htmlFor="redact" help="请求里的 API 密钥、私钥、令牌和密码以占位符发给供应商，回复中再换回原值。" changed={d.isChanged("redact")}>
            <ToggleField id="redact" label="密钥与凭证" checked={d.value("redact")} onChange={(v) => d.set("redact", v)} />
          </SettingRow>
          <SettingRow label="保持密钥格式" htmlFor="shape" help="密钥替换成同样格式的假密钥（sk_… 换成另一个 sk_…），而不是占位符。" changed={d.isChanged("redactShape")}>
            <ToggleField id="shape" label="保持密钥格式" checked={d.value("redactShape")} onChange={(v) => d.set("redactShape", v)} />
          </SettingRow>
          <SettingRow label="个人信息" htmlFor="personal" help="邮箱、手机号、身份证号与银行卡号同样以占位符发送。" changed={d.isChanged("redactPersonal")}>
            <ToggleField id="personal" label="个人信息" checked={d.value("redactPersonal")} onChange={(v) => d.set("redactPersonal", v)} />
          </SettingRow>
        </SettingsSection>

        <SettingsSection title="自定义词">
          <SettingRow label="词语" htmlFor="words" help="每行一个，出现时以占位符发送。" changed={d.isChanged("redactWords")} className="sm:items-start">
            <Textarea
              id="words"
              className="min-h-24 font-mono text-xs sm:text-xs"
              value={words.join("\n")}
              onChange={(e) => d.set("redactWords", e.target.value.split("\n").map((w) => w.trimEnd()).filter((w, i, all) => w || i === all.length - 1))}
              spellCheck={false}
            />
          </SettingRow>
          <SettingRow label="不区分大小写" htmlFor="anycase" changed={d.isChanged("redactWordsAnyCase")}>
            <ToggleField id="anycase" label="不区分大小写" checked={d.value("redactWordsAnyCase")} onChange={(v) => d.set("redactWordsAnyCase", v)} />
          </SettingRow>
          <SettingRow label="只匹配完整的词" htmlFor="whole" help="关闭时，词语出现在更长的词里也会被替换。" changed={d.isChanged("redactWordsWhole")}>
            <ToggleField id="whole" label="只匹配完整的词" checked={d.value("redactWordsWhole")} onChange={(v) => d.set("redactWordsWhole", v)} />
          </SettingRow>
        </SettingsSection>

        <MaskingRules rules={q.data.redactRules ?? []} />
      </div>
      <SaveBar changed={d.changed} saving={d.saving} onDiscard={d.discard} onSave={d.save} />
    </div>
  );
}
