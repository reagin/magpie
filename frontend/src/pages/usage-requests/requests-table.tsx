import { useMemo, useState } from "react";
import { ArrowDown, ArrowUp } from "lucide-react";
import type { RequestRow } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark } from "@/components/status-mark";
import { cn } from "cn";
import { formatDateTime, formatInt, formatMoney, formatMs, formatTokens } from "@/utils/format";

type Col = { key: string; label: string; className: string; value: (r: RequestRow) => string | number; render: (r: RequestRow) => React.ReactNode };

const failed = (r: RequestRow) => !!r.err || (r.status !== 0 && r.status >= 400);

const cols: Col[] = [
  { key: "t", label: "时间", className: "w-32 shrink-0", value: (r) => r.t, render: (r) => <span className="text-xs tabular-nums text-muted-foreground">{formatDateTime(r.t)}</span> },
  {
    key: "provider", label: "供应商", className: "w-36 shrink-0 max-md:hidden", value: (r) => r.providerName || r.provider,
    render: (r) => <span className="flex min-w-0 items-center gap-2"><ProviderIcon name={r.icon} className="size-4" /><span className="truncate">{r.providerName || r.provider}</span></span>,
  },
  { key: "model", label: "模型", className: "min-w-0 flex-1", value: (r) => r.model || r.ep || "", render: (r) => <span className="block truncate font-mono text-xs" title={r.model || r.ep}>{r.model || r.ep || "—"}</span> },
  { key: "key", label: "调用方", className: "w-28 shrink-0 max-lg:hidden", value: (r) => r.callerKeyName || r.agentName, render: (r) => <span className="block truncate text-xs text-muted-foreground">{r.callerKeyName || r.agentName || "—"}</span> },
  { key: "in", label: "输入", className: "w-16 shrink-0 text-right max-sm:hidden", value: (r) => r.in, render: (r) => <span className="text-xs tabular-nums">{formatTokens(r.in)}</span> },
  { key: "out", label: "输出", className: "w-16 shrink-0 text-right max-sm:hidden", value: (r) => r.out, render: (r) => <span className="text-xs tabular-nums">{formatTokens(r.out)}</span> },
  { key: "ms", label: "耗时", className: "w-16 shrink-0 text-right max-md:hidden", value: (r) => r.ms, render: (r) => <span className="text-xs tabular-nums text-muted-foreground">{formatMs(r.ms)}</span> },
  { key: "cost", label: "费用", className: "w-20 shrink-0 text-right", value: (r) => r.cost, render: (r) => <span className="text-xs tabular-nums">{r.priced ? formatMoney(r.cost) : "—"}</span> },
];

// RequestsTable is the page of requests the ledger answered, newest
// first; a column's header sorts the page by it.
export function RequestsTable({ rows }: { rows: RequestRow[] }) {
  const [sort, setSort] = useState<{ key: string; desc: boolean } | null>(null);
  const sorted = useMemo(() => {
    if (!sort) return rows;
    const col = cols.find((c) => c.key === sort.key)!;
    return [...rows].sort((a, b) => {
      const x = col.value(a), y = col.value(b);
      const c = x < y ? -1 : x > y ? 1 : 0;
      return sort.desc ? -c : c;
    });
  }, [rows, sort]);
  const cycle = (key: string) => setSort((s) => (s?.key !== key ? { key, desc: true } : s.desc ? { key, desc: false } : null));
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-3 border-b border-hairline px-3 text-2xs font-semibold tracking-[.05em] text-muted-foreground" role="row">
        <span className="w-3 shrink-0" />
        {cols.map((c) => (
          <button key={c.key} type="button" onClick={() => cycle(c.key)} aria-sort={sort?.key === c.key ? (sort.desc ? "descending" : "ascending") : "none"} className={cn("flex cursor-pointer items-center gap-1 outline-none hover:text-foreground focus-visible:underline", c.className, c.className.includes("text-right") && "justify-end")}>
            {c.label}
            {sort?.key === c.key && (sort.desc ? <ArrowDown className="size-3" /> : <ArrowUp className="size-3" />)}
          </button>
        ))}
      </div>
      <div className="min-h-0 flex-1 divide-y divide-hairline overflow-y-auto">
        {sorted.map((r, i) => (
          <div key={`${r.t}-${i}`} className="flex h-9 items-center gap-3 px-3 hover:bg-surface-2" title={failed(r) ? r.err || `HTTP ${r.status}` : undefined}>
            <StatusMark status={failed(r) ? "fail" : "ok"} className="w-3" />
            {cols.map((c) => <div key={c.key} className={cn("min-w-0", c.className)}>{c.render(r)}</div>)}
          </div>
        ))}
      </div>
      <span className="sr-only">{formatInt(rows.length)} 行</span>
    </div>
  );
}
