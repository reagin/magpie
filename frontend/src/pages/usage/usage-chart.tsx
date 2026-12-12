import type { Bucket } from "@/api/usage.api";
import { formatInt, formatTokens } from "@/utils/format";

// every nth label under the bars, so they never crowd: hours by four,
// days by about a week's worth
const every = (n: number) => (n <= 8 ? 1 : n <= 24 ? 4 : Math.ceil(n / 6));

// UsageChart is the tokens of each bucket of the period as bars, input
// below output, its largest bucket named at the top and the hours or days
// under it; a bucket's calls and failures are on hover.
export function UsageChart({ series }: { series: Bucket[] }) {
  const tokens = (b: Bucket) => b.input + b.output;
  const max = Math.max(...series.map(tokens), 0);
  const step = every(series.length);
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex h-32 items-end gap-[3px]" role="img" aria-label="各时段 token 用量">
        {series.map((b) => {
          const t = tokens(b);
          const h = max ? (t / max) * 100 : 0;
          const out = t ? (b.output / t) * h : 0;
          const tip = [`${b.label} · ${formatTokens(t)} token`, `输入 ${formatTokens(b.input)} · 输出 ${formatTokens(b.output)}`, `${formatInt(b.calls)} 次调用${b.errors ? ` · ${formatInt(b.errors)} 次失败` : ""}`].join("\n");
          return (
            <div key={b.time} className="group flex h-full min-w-0 flex-1 flex-col justify-end" title={tip}>
              <div className="w-full rounded-t-[3px] bg-chart-1 group-hover:brightness-110" style={{ height: `${out}%`, minHeight: b.output ? 2 : 0 }} />
              <div className="w-full bg-chart-1/45 group-hover:bg-chart-1/60" style={{ height: `${h - out}%`, minHeight: b.input && !b.output ? 2 : 0 }} />
              <div className="h-px w-full bg-hairline" />
            </div>
          );
        })}
      </div>
      <div className="flex gap-[3px] text-2xs text-text-faint tabular-nums">
        {series.map((b, i) => (
          <span key={b.time} className="min-w-0 flex-1 overflow-visible text-center whitespace-nowrap">
            {i % step === 0 || i === series.length - 1 ? b.label : ""}
          </span>
        ))}
      </div>
      {max > 0 && <span className="sr-only">最多 {formatTokens(max)} token</span>}
    </div>
  );
}
