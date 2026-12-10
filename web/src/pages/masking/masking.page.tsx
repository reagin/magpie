import { useQuery } from "@tanstack/react-query";
import { NavLink } from "react-router";
import { getMaskingSummary, maskingSummaryKey } from "@/api/masking.api";
import { List, ListRow } from "@/components/list";
import { RegionError, RegionLoading } from "@/components/region-state";
import { useSettings } from "@/hooks/use-settings";
import { formatInt } from "@/utils/format";

function Readout({ label, value }: { label: string; value: number | undefined }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-xl font-semibold tabular-nums">{value === undefined ? "—" : formatInt(value)}</span>
      <span className="text-sub text-muted-foreground">{label}</span>
    </div>
  );
}

// MaskingPage is what masking did today, and where it is set.
export function MaskingPage() {
  const q = useQuery({ queryKey: maskingSummaryKey, queryFn: ({ signal }) => getMaskingSummary(signal), refetchInterval: 10_000 });
  const s = useSettings();
  const on = [s.data?.redact && "密钥与凭证", s.data?.redactPersonal && "个人信息", (s.data?.redactWords?.length ?? 0) > 0 && "自定义词", (s.data?.redactRules?.length ?? 0) > 0 && "自定义规则"].filter(Boolean);
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 pt-1 pb-4">
      {q.isPending ? (
        <RegionLoading />
      ) : q.isError ? (
        <RegionError title="读取脱敏记录失败" error={q.error} />
      ) : q.data.requests === 0 ? (
        <List><p className="px-4 py-5 text-center text-xs text-muted-foreground">今天还没有脱敏过的请求。请求里出现密钥或个人信息时，会在发出前替换成占位符，并在这里计数。</p></List>
      ) : (
        <List>
          <div className="grid grid-cols-3 gap-4 px-4 py-3.5">
            <Readout label="今日脱敏的请求" value={q.data.requests} />
            <Readout label="替换的值" value={q.data.n} />
            <Readout label="不同的值" value={q.data.distinct} />
          </div>
        </List>
      )}
      <List>
        <ListRow
          name="脱敏范围"
          sub={on.length ? `已开启：${on.join("、")}` : "未开启"}
          end={<NavLink to="/settings/privacy" className="text-xs text-ctl hover:text-foreground">设置 › 隐私</NavLink>}
        />
      </List>
    </div>
  );
}
