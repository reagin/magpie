import { useEffect, useState } from "react";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { Search, Shield, ShieldCheck } from "lucide-react";
import { toast } from "sonner";
import { clearMasking, getMaskingRecords, getMaskingSummary, maskingKey, type MaskingSummary } from "@/api/masking.api";
import { saveSettings } from "@/api/settings.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { List, ListRow } from "@/components/list";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useSettings, useSettingsChange } from "@/hooks/use-settings";
import { useSettingsDialog } from "@/hooks/use-settings-dialog";
import { formatInt } from "@/utils/format";
import { secretKinds } from "./kinds";
import { RecordRows, ValueRows } from "./masked-list";

// records are kept for 30 days, so the page reads all of them
const days = 30;

type Facet = "" | "secret" | "rule" | "model" | "blocked";
// the filters, each with how many places it holds
const facets: { value: Facet; label: string; count: (s: MaskingSummary) => number }[] = [
  { value: "", label: "全部", count: (s) => s.n },
  { value: "secret", label: "机密", count: (s) => s.kinds.filter((k) => secretKinds.includes(k.name)).reduce((a, k) => a + k.n, 0) },
  { value: "rule", label: "规则", count: (s) => s.by?.rule ?? 0 },
  { value: "model", label: "本地模型", count: (s) => s.by?.model ?? 0 },
  { value: "blocked", label: "已拦截", count: (s) => s.blocked ?? 0 },
];

function Readout({ label, value }: { label: string; value: number }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5 px-4 py-3.5">
      <span className="text-xl font-semibold tabular-nums">{formatInt(value)}</span>
      <span className="text-sub text-muted-foreground">{label}</span>
    </div>
  );
}

// what masking does while it is off, and the one step that turns it on
function OffCard() {
  const turnOn = useSettingsChange<void>("打开脱敏失败", () => saveSettings({ redact: true }));
  const settings = useSettingsDialog();
  return (
    <List>
      <div className="flex flex-col items-center gap-3 px-6 py-8 text-center">
        <Shield className="size-7 text-text-faint" strokeWidth={1.5} />
        <div className="text-base font-semibold">请求按原样发给厂商</div>
        <p className="max-w-md text-sub text-text-secondary">打开脱敏后，密钥、密码、令牌这些值在离开网关前会换成占位符，回复里再换回来。打开「个人信息」后，邮箱和手机号也会。每条请求遮了什么，都会显示在这里。</p>
        <Button onClick={() => turnOn.mutate()}><ShieldCheck />打开脱敏</Button>
        <span className="text-sub text-text-faint">也可以在这里调整：<button type="button" className="cursor-pointer text-ctl hover:text-foreground" onClick={() => settings.open("privacy")}>设置 › 隐私</button></span>
      </div>
    </List>
  );
}

// MaskingPage is what masking changed: each request it masked, or each
// value, by kind and finder, searchable by what a value was; and the way
// to turn it on while it is off.
export function MaskingPage() {
  const s = useSettings();
  const settings = useSettingsDialog();
  const qc = useQueryClient();
  const [mode, setMode] = useState<"records" | "values">("records");
  const [facet, setFacet] = useState<Facet>("");
  const [typed, setTyped] = useState("");
  const [q, setQ] = useState("");
  const [clearing, setClearing] = useState(false);
  useEffect(() => {
    const t = window.setTimeout(() => setQ(typed.trim()), 300);
    return () => window.clearTimeout(t);
  }, [typed]);

  const sum = useQuery({ queryKey: [...maskingKey, "summary", days], queryFn: ({ signal }) => getMaskingSummary(days, signal), refetchInterval: 5_000 });
  const filter = {
    kind: facet === "secret" ? secretKinds.join(",") : undefined,
    by: facet === "rule" || facet === "model" ? facet : undefined,
    blocked: facet === "blocked",
    q: q || undefined,
    limit: 100,
  };
  const recs = useQuery({
    queryKey: [...maskingKey, "records", filter],
    queryFn: ({ signal }) => getMaskingRecords(filter, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
    enabled: mode === "records",
  });

  const st = s.data;
  const on = !!(st?.redact || st?.redactPersonal || st?.redactWords?.length || st?.redactRules?.length);
  const scope = [st?.redact && "密钥与凭证", st?.redactPersonal && "个人信息", (st?.redactWords?.length ?? 0) > 0 && "自定义词", (st?.redactRules?.length ?? 0) > 0 && "自定义规则"].filter(Boolean);
  const data = sum.data;
  const kinds = data?.kinds ?? [];
  const shownFacets = data ? facets.filter((f) => f.value === "" || f.count(data) > 0) : facets.slice(0, 1);
  const values = (data?.values ?? []).filter((v) =>
    (facet !== "secret" || secretKinds.includes(v.kind)) && (facet !== "rule" && facet !== "model" || v.by === facet) && facet !== "blocked",
  );
  const clear = async () => {
    setClearing(false);
    try {
      await clearMasking();
      await qc.invalidateQueries({ queryKey: maskingKey });
      toast.success("已清除脱敏记录");
    } catch (e) {
      toast.error("清除脱敏记录失败", { description: (e as Error).message });
    }
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pt-1 pb-4 *:shrink-0">
      {st && !on ? (
        <OffCard />
      ) : st ? (
        <List>
          <ListRow name="脱敏已开启" sub={scope.join("、")} end={<button type="button" className="cursor-pointer text-xs text-ctl hover:text-foreground" onClick={() => settings.open("privacy")}>设置 › 隐私</button>} />
          {data && data.requests > 0 && (
            <div className="grid grid-cols-3 gap-px bg-hairline *:bg-card">
              <Readout label="30 天内脱敏的请求" value={data.requests} />
              <Readout label="替换的值" value={data.n} />
              <Readout label="不同的值" value={data.distinct} />
            </div>
          )}
        </List>
      ) : null}
      <section className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Segmented label="列出方式" value={mode} onChange={setMode} items={[{ value: "records", label: "按请求" }, { value: "values", label: "按值" }]} />
          {shownFacets.length > 1 && (
            <Segmented<Facet> label="筛选" size="sm" value={facet} onChange={setFacet} items={shownFacets.map((f) => ({ value: f.value, label: data ? `${f.label} ${formatInt(f.count(data))}` : f.label }))} />
          )}
          <span className="flex-1" />
          {mode === "records" && (
            <div className="relative w-[220px] max-sm:w-full">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-text-faint" />
              <Input className="h-[27px] pl-8" placeholder="查找脱敏过的词" value={typed} onChange={(e) => setTyped(e.target.value)} onKeyDown={(e) => e.key === "Escape" && setTyped("")} aria-label="查找脱敏过的词" title="按原值查找：网关重启前遮过的值查不到" />
            </div>
          )}
        </div>
        <List>
          {mode === "records" ? (
            recs.isPending ? (
              <RegionLoading />
            ) : recs.isError && !recs.data ? (
              <RegionError title="读取脱敏记录失败" error={recs.error} />
            ) : !recs.data.records.length ? (
              <RegionEmpty icon={q ? Search : Shield} title={q ? `没有遮过“${q}”的请求` : "还没有脱敏过任何内容"} className="py-10" />
            ) : (
              <div className="max-h-[560px] overflow-y-auto"><RecordRows records={recs.data.records} kinds={kinds} /></div>
            )
          ) : sum.isPending ? (
            <RegionLoading />
          ) : sum.isError && !sum.data ? (
            <RegionError title="读取脱敏记录失败" error={sum.error} />
          ) : !values.length ? (
            <RegionEmpty icon={Shield} title="还没有脱敏过任何内容" className="py-10" />
          ) : (
            <div className="max-h-[560px] overflow-y-auto"><ValueRows values={values} kinds={kinds} /></div>
          )}
        </List>
        <div className="flex flex-wrap items-center gap-2 px-0.5 text-sub text-text-faint">
          <span className="flex-1">记录只存在网关上，保留 30 天，不含原值</span>
          {(data?.requests ?? 0) > 0 && <Button variant="destructive" onClick={() => setClearing(true)}>清除记录…</Button>}
        </div>
      </section>
      <ConfirmDialog
        open={clearing}
        onOpenChange={setClearing}
        title="清除脱敏记录？"
        description="每条请求遮了什么的记录都会删除，删除后不能恢复。脱敏设置不变。"
        action="清除"
        onConfirm={() => void clear()}
      />
    </div>
  );
}
