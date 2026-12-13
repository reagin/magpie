import { toast } from "sonner";
import type { OTel, SettingsState } from "@/api/settings.api";
import { ChoiceField, LinesField, SettingRow, SettingsSection, TextField, ToggleField } from "@/components/settings-form";
import { useSettingSave } from "@/hooks/use-settings";

// a header typed as name=value (or name: value); a line without a name is
// left out
function headersOf(lines: string[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const l of lines) {
    const at = l.search(/[=:]/);
    const name = at > 0 ? l.slice(0, at).trim() : "";
    if (name) out[name] = l.slice(at + 1).trim();
  }
  return out;
}

// ObservabilitySection is the export of the gateway's calls to an
// OTLP/HTTP collector: where, with which headers, metrics or not, and how
// much of each call's request and reply goes with it.
export function ObservabilitySection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  const o: OTel = s.otel ?? {};
  const put = (change: Partial<OTel>) => save("otel", { ...o, ...change });
  const content = o.bodies ? (o.bodiesWhole ? "whole" : "bodies") : "";
  return (
    <SettingsSection title="OTLP 导出">
      <SettingRow label="导出链路" sub="把经过网关的每次调用作为链路发给采集服务，如 Langfuse、Jaeger、Grafana Tempo">
        <ToggleField
          label="导出链路"
          checked={o.enabled}
          onChange={(v) => {
            if (v && !o.endpoint) toast.error("先填写采集服务地址");
            else put({ enabled: v });
          }}
        />
      </SettingRow>
      <SettingRow label="采集服务地址" htmlFor="otlp-endpoint" sub="OTLP/HTTP 的基础地址，或 Langfuse 的 /api/public/otel">
        <TextField id="otlp-endpoint" className="w-72" value={o.endpoint} onCommit={(v) => put({ endpoint: v, enabled: !!v && o.enabled })} placeholder="https://cloud.langfuse.com/api/public/otel" />
      </SettingRow>
      <SettingRow label="请求头" htmlFor="otlp-headers" sub="每行一个 name=value，如 Authorization=Basic …" className="items-start">
        <LinesField id="otlp-headers" value={Object.entries(o.headers ?? {}).map(([k, v]) => `${k}=${v}`)} onCommit={(v) => put({ headers: headersOf(v) })} />
      </SettingRow>
      <SettingRow label="导出指标" sub="同时发送耗时与 token 直方图；只收链路的服务（如 Langfuse）请保持关闭">
        <ToggleField label="导出指标" checked={o.metrics} onChange={(v) => put({ metrics: v })} />
      </SettingRow>
      <SettingRow label="链路内容" hint="仅元数据时提示词与回复留在网关里；带内容时，请求与回复（密钥已脱敏）随链路发出">
        <ChoiceField
          label="链路内容"
          value={content}
          onChange={(v) => put({ bodies: v !== "", bodiesWhole: v === "whole" })}
          choices={[{ value: "", label: "仅元数据" }, { value: "bodies", label: "最多 256 KB" }, { value: "whole", label: "完整内容" }]}
        />
      </SettingRow>
    </SettingsSection>
  );
}
