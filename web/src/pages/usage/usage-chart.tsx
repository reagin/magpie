import type { Bucket } from "@/api/usage.api";
import { formatInt } from "@/utils/format";

// UsageChart is the calls of each bucket of the period as bars, the
// failed part of each in the danger colour.
export function UsageChart({ series }: { series: Bucket[] }) {
  const max = Math.max(1, ...series.map((b) => b.calls));
  return (
    <div className="flex h-32 items-end gap-[3px]" role="img" aria-label="各时段请求数">
      {series.map((b) => {
        const h = (b.calls / max) * 100;
        const failed = b.calls ? (b.errors / b.calls) * h : 0;
        return (
          <div key={b.time} className="group relative flex h-full min-w-0 flex-1 flex-col justify-end" title={`${b.label} · ${formatInt(b.calls)} 次请求${b.errors ? `，${formatInt(b.errors)} 次失败` : ""}`}>
            <div className="w-full rounded-t-[3px] bg-chart-1/80 group-hover:bg-chart-1" style={{ height: `${h - failed}%`, minHeight: b.calls ? 2 : 0 }} />
            {failed > 0 && <div className="w-full bg-destructive/80" style={{ height: `${failed}%` }} />}
            <div className="h-px w-full bg-hairline" />
          </div>
        );
      })}
    </div>
  );
}
