import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { changePrivacyModel, getPrivacyModel, modelName, privacyModelKey, type PrivacyModel, type PrivacyModelChange } from "@/api/privacy-model.api";
import type { SettingsState } from "@/api/settings.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ChoiceField, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { Button } from "@/components/ui/button";
import { cn } from "cn";
import { formatBytes } from "@/utils/format";

// the thresholds offered beside the model's own, and the one set if it
// is none of these
const scores = [0.5, 0.6, 0.7, 0.75, 0.85, 0.9, 0.95];

// the model's state in a few words: its download, where it runs, or why
// it can't
function stateOf(m: PrivacyModel): { text: string; bad?: boolean } {
  if (m.downloading) {
    const pct = m.total ? Math.floor(((m.done ?? 0) / m.total) * 100) : 0;
    return { text: `下载中 ${pct}% · ${formatBytes(m.done)} / ${formatBytes(m.total || m.size)}` };
  }
  if (m.error) return { text: `下载失败：${m.error}`, bad: true };
  if (!m.supported) return { text: "这台机器上不能运行", bad: true };
  if (!m.installed) return { text: `${formatBytes(m.size)}，首次用到时下载` };
  if (m.failed) return { text: `上次没有读完：${m.failed}`, bad: true };
  if (m.loading) return { text: "正在载入" };
  return { text: `已下载 · ${formatBytes(m.size)} · 在 ${m.via ? `${m.via} · ` : ""}${m.device || "CPU"} 上运行` };
}

// LocalModel is masking's local model: a token classifier downloaded to
// this machine that finds names, addresses and the rest the rules can't,
// never sending the text anywhere. While it downloads the rules mask
// alone, and its state is read every second.
export function LocalModel({ s }: { s: SettingsState }) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: privacyModelKey,
    queryFn: ({ signal }) => getPrivacyModel(signal),
    refetchInterval: (r) => (r.state.data?.downloading || r.state.data?.loading ? 1000 : false),
  });
  const change = useMutation({
    mutationFn: (c: PrivacyModelChange) => changePrivacyModel(c),
    onSuccess: (pm) => qc.setQueryData(privacyModelKey, pm),
    onError: (e) => toast.error("更改本地模型失败", { description: e.message }),
  });
  const [removing, setRemoving] = useState(false);
  const m = q.data;
  const masks = s.redact || s.redactPersonal;
  const kept = m?.models.filter((x) => x.installed) ?? [];
  const state = m && stateOf(m);

  return (
    <SettingsSection title="本地模型">
      <SettingRow label="用本地模型查找" sub={masks ? "规则之外，再用下载到本机的模型找出姓名、地址等个人信息，文本不离开本机" : "先打开上面的「密钥与凭证」或「个人信息」"}>
        {m ? (
          <ToggleField label="用本地模型查找" checked={m.on} onChange={(v) => change.mutate({ do: v ? "on" : "off" })} />
        ) : (
          <span className="text-xs text-muted-foreground">{q.isError ? "读取失败" : "读取中…"}</span>
        )}
      </SettingRow>
      {m?.on && state && (
        <>
          <SettingRow label="模型" sub={<span className={cn(state.bad && "text-destructive")}>{state.text}</span>}>
            {m.downloading && <Button variant="ghost" onClick={() => change.mutate({ do: "cancel" })}>取消下载</Button>}
            <ChoiceField
              select
              label="模型"
              value={m.model}
              onChange={(v) => change.mutate({ do: "pick", model: v })}
              choices={m.models.map((x) => ({ value: x.model, label: `${modelName(x)} · ${x.installed ? "" : "需下载 "}${formatBytes(x.size)}` }))}
            />
          </SettingRow>
          <SettingRow label="置信度阈值" hint="模型把握低于这个值的结果不脱敏：调高漏掉的多，调低误遮的多">
            <ChoiceField
              select
              label="置信度阈值"
              value={m.minScore === m.defaultScore ? "" : String(m.minScore)}
              onChange={(v) => change.mutate({ do: "score", score: Number(v) || 0 })}
              choices={[{ value: "", label: `默认（${m.defaultScore}）` }, ...[...new Set([...scores, m.minScore])].filter((x) => x !== m.defaultScore).sort().map((x) => ({ value: String(x), label: String(x) }))]}
            />
          </SettingRow>
        </>
      )}
      {kept.length > 0 && (
        <SettingRow label="已下载的模型" sub={`${kept.map(modelName).join("、")} · 共 ${formatBytes(kept.reduce((a, x) => a + x.size, 0))} · ${m?.folder}`}>
          <Button variant="destructive" onClick={() => setRemoving(true)}>删除…</Button>
        </SettingRow>
      )}
      <ConfirmDialog
        open={removing}
        onOpenChange={setRemoving}
        title="删除已下载的模型？"
        description={`本地模型会关闭，${m?.folder ?? ""} 里下载的文件全部删除；之后再打开需要重新下载。`}
        action="删除"
        onConfirm={() => { setRemoving(false); change.mutate({ do: "remove" }); }}
      />
    </SettingsSection>
  );
}
